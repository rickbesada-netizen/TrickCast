package trickcast

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	"doubletake/internal/airplay"
)

const (
	// How long after capture the TV shows a frame: room for the phone's encoder
	// and ordinary Wi-Fi.
	airplayLead  = 250 * time.Millisecond
	videoBacklog = 400 * time.Millisecond
)

var errGaveUp = errors.New("pairing cancelled")

// StartAirPlay mirrors to an Apple TV, a Mac or a TV with AirPlay. deviceID is
// the id the TV advertises ("" if unknown); pairings are kept in savedPath.
// olderSound is for TVs that show the picture and stay silent.
func StartAirPlay(host string, port int, deviceID, savedPath, phoneName string, width, height, fps, kbps int, sound, olderSound bool, l Listener) *Session {
	s := newSession(l)
	airplay.SetSenderName(phoneName)
	go func() {
		l.OnStatus("connecting", "")
		run := &airplayRun{Session: s, host: host, port: port, deviceID: deviceID, savedPath: savedPath,
			width: width, height: height, fps: fps, kbps: kbps, sound: sound, olderSound: olderSound}
		s.end(run.run())
	}()
	return s
}

// ForgetPairings removes every saved AirPlay pairing.
func ForgetPairings(savedPath string) error {
	if err := os.Remove(savedPath); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

type airplayRun struct {
	*Session
	host, deviceID, savedPath string
	port, width, height, fps  int
	kbps                      int
	sound, olderSound         bool
	password                  string
	client                    *airplay.AirPlayClient
	info                      *airplay.ReceiverInfo
	store                     *airplay.CredentialStore
}

func (r *airplayRun) connect() error {
	if r.client != nil {
		_ = r.client.Close()
	}
	r.client = airplay.NewAirPlayClient(r.host, r.port)
	r.client.SetPassword(r.password)
	if err := r.client.Connect(r.ctx); err != nil {
		return err
	}
	previous := r.info
	info, err := r.client.GetInfo()
	if err != nil {
		return err
	}
	if previous != nil && !strings.EqualFold(previous.DeviceID, info.DeviceID) {
		return airplay.ErrReceiverNotAuthenticated
	}
	r.info = info
	return nil
}

func (r *airplayRun) ask(kind string) (string, error) {
	select { // forget an answer to an earlier question
	case <-r.codes:
	default:
	}
	r.listener.OnCodeNeeded(kind)
	select {
	case code := <-r.codes:
		if code == "" {
			return "", errGaveUp
		}
		return code, nil
	case <-r.ctx.Done():
		return "", r.ctx.Err()
	case <-time.After(3 * time.Minute):
		return "", errGaveUp
	}
}

func (r *airplayRun) save() {
	receiver := r.client.ReceiverIdentity()
	if r.client.PairKeys == nil || receiver == nil {
		return
	}
	keys := r.client.PairKeys
	if err := r.store.SavePairing(r.info.DeviceID, r.client.PairingID, keys.Ed25519Public, keys.Ed25519Private, r.client.PairingProtocol(), receiver); err != nil {
		log.Printf("could not save the pairing: %v", err)
	}
}

// legacyPassword: the receiver's set password is its pairing code.
func (r *airplayRun) legacyPassword() bool {
	return r.info.RequiresPassword() && r.info.RequiredPairingCredential() != airplay.PairingCredentialNone
}

// pairWithCode pairs with a PIN the TV shows, or its password. again is for a TV
// paired before, which must prove who it is.
func (r *airplayRun) pairWithCode(again bool) error {
	for attempt := 1; ; attempt++ {
		code := r.password
		if !r.legacyPassword() {
			if err := r.client.StartPINDisplay(); err != nil {
				log.Printf("asking for a PIN: %v", err)
			}
			var err error
			if code, err = r.ask("pin"); err != nil {
				return err
			}
		}
		var err error
		if again {
			err = r.client.PairWithCode(r.ctx, code)
		} else {
			err = r.client.Pair(r.ctx, code)
		}
		if err == nil {
			r.save()
			return nil
		}
		if r.ctx.Err() != nil {
			return r.ctx.Err()
		}
		if attempt == 3 {
			return fmt.Errorf("pairing did not work, check the code on the TV: %w", err)
		}
		log.Printf("pairing attempt %d: %v", attempt, err)
		if r.legacyPassword() {
			if r.password, err = r.ask("password"); err != nil {
				return err
			}
		}
		if err := r.connect(); err != nil {
			return err
		}
	}
}

func (r *airplayRun) pairNew() error {
	if r.legacyPassword() || r.info.RequiredPairingCredential() == airplay.PairingCredentialPIN {
		return r.pairWithCode(false)
	}
	err := r.client.Pair(r.ctx, "")
	if err == nil || r.ctx.Err() != nil {
		return err
	}
	if r.info.RequiresPassword() {
		return fmt.Errorf("the TV did not accept the password: %w", err)
	}
	log.Printf("pairing without a code: %v", err)
	if err := r.connect(); err != nil {
		return err
	}
	return r.pairWithCode(false)
}

func (r *airplayRun) pair() error {
	saved, err := r.store.LookupReceiver(r.deviceID, r.info.DeviceID)
	if err != nil {
		return fmt.Errorf("%w: %v", airplay.ErrReceiverNotAuthenticated, err)
	}
	if !saved.HasPairingCredentials() {
		return r.pairNew()
	}
	var verifyErr error
	step := airplay.AfterSavedPairing(saved, func() error {
		if verifyErr = r.client.RestorePairingCredentials(saved); verifyErr == nil {
			verifyErr = r.client.PairVerify(r.ctx)
		}
		return verifyErr
	})
	if step == airplay.SavedPairingVerified {
		return nil
	}
	if step == airplay.SavedPairingRefuse || r.ctx.Err() != nil {
		return verifyErr
	}
	if verifyErr != nil {
		if err := r.connect(); err != nil {
			return err
		}
	}
	if step == airplay.SavedPairingPairAsNew {
		return r.pairNew()
	}
	return r.pairWithCode(true)
}

func (r *airplayRun) run() error {
	var err error
	if r.store, err = airplay.NewCredentialStore(r.savedPath); err != nil {
		return err
	}
	if err := r.connect(); err != nil {
		return err
	}
	defer func() { _ = r.client.Close() }()
	go func() { // unblocks any request in progress when Stop is called
		<-r.ctx.Done()
		time.Sleep(1500 * time.Millisecond) // but lets TEARDOWN out first
		_ = r.client.Close()
	}()
	if r.info.RequiresPassword() {
		if r.password, err = r.ask("password"); err != nil {
			return err
		}
		r.client.SetPassword(r.password)
	}
	if err := r.pair(); err != nil {
		return err
	}
	if r.client.FpEkey == nil {
		if err := r.client.FairPlaySetup(r.ctx); err != nil && !errors.Is(err, airplay.ErrFairPlayUnsupported) {
			return fmt.Errorf("the TV did not allow mirroring: %w", err)
		}
	}

	queue := newVideoQueue(r.listener, r.kbps)
	defer queue.close()
	started := false
	width, height := r.width, r.height
	prepare := func(w, h int, _ airplay.VideoCodec) (airplay.VideoPreparationResult, error) {
		if !started {
			started, width, height = true, w, h
			r.mu.Lock()
			r.video = queue.put
			r.mu.Unlock()
			r.listener.OnVideoWanted("h264", w, h, r.fps, r.kbps)
		}
		return airplay.VideoPreparationResult{}, nil
	}
	config := airplay.StreamConfig{
		FPS: r.fps, TargetWidth: r.width, TargetHeight: r.height, Bitrate: r.kbps, VideoCodec: airplay.VideoCodecH264,
		PreferredAudioCodec: airplay.AudioCodecALAC, PlayoutLatency: airplayLead, NoAudio: !r.sound, ControlPortAudio: r.olderSound,
	}
	session, err := r.client.SetupMirrorWithCalibratedVideoPreparation(r.ctx, config, prepare)
	if errors.Is(err, airplay.ErrCredentialsRequired) {
		if r.password, err = r.ask("password"); err != nil {
			return err
		}
		r.client.SetPassword(r.password)
		session, err = r.client.SetupMirrorWithCalibratedVideoPreparation(r.ctx, config, prepare)
	}
	if err != nil {
		return fmt.Errorf("the TV did not start mirroring: %w", err)
	}
	defer session.Close()

	capture := airplay.NewExternalCapture(queue.next, queue.close, width, height, r.fps, r.kbps)
	defer capture.Stop()
	go func() {
		<-r.ctx.Done()
		capture.Stop()
	}()
	r.mu.Lock()
	r.airplay = session
	r.mu.Unlock()
	if r.sound && session.HasAudio() {
		pcm := newPCMQueue(r.ctx)
		audio, err := airplay.NewExternalAudio(r.ctx, session.AudioCodec(), pcm.next)
		if err != nil {
			log.Printf("no sound: %v", err)
		} else {
			defer audio.Stop()
			r.mu.Lock()
			r.audio = pcm.put
			r.mu.Unlock()
			r.listener.OnAudioWanted("pcm")
			go func() {
				if err := session.StreamAudio(r.ctx, audio, session.AudioStream()); err != nil && r.ctx.Err() == nil {
					log.Printf("sound stopped: %v", err)
				}
			}()
		}
	}
	r.listener.OnStatus("live", "")
	r.listener.OnKeyframeWanted()
	if err := session.StreamFrames(r.ctx, capture, 0); err != nil && r.ctx.Err() == nil {
		return fmt.Errorf("the TV ended mirroring: %w", err)
	}
	return nil
}

// videoQueue sits between the encoder and the connection. When the network
// falls behind it drops up to the next keyframe rather than showing old
// pictures, and asks for a lower bitrate.
type videoQueue struct {
	listener Listener
	mu       sync.Mutex
	ready    *sync.Cond
	units    []airplay.VideoAccessUnit
	needKey  bool
	closed   bool
	top      int
	kbps     int
	lastAsk  time.Time
	lastRate time.Time
}

func newVideoQueue(l Listener, kbps int) *videoQueue {
	q := &videoQueue{listener: l, needKey: true, top: kbps, kbps: kbps, lastRate: time.Now()}
	q.ready = sync.NewCond(&q.mu)
	return q
}

func (q *videoQueue) put(data []byte, key bool, at time.Time) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return nil
	}
	now := time.Now()
	if len(q.units) > 1 && now.Sub(q.units[0].PTS) > videoBacklog {
		q.units, q.needKey = nil, true
		q.rate(now, max(min(700, q.top), q.kbps*7/10))
	} else if now.Sub(q.lastRate) > 8*time.Second && q.kbps < q.top {
		q.rate(now, min(q.top, q.kbps*115/100+1))
	}
	if q.needKey && !key {
		if now.Sub(q.lastAsk) > 700*time.Millisecond {
			q.lastAsk = now
			go q.listener.OnKeyframeWanted()
		}
		return nil
	}
	q.needKey = false
	q.units = append(q.units, airplay.VideoAccessUnit{AnnexB: data, PTS: at})
	q.ready.Signal()
	return nil
}

func (q *videoQueue) rate(now time.Time, kbps int) {
	q.lastRate = now
	if kbps != q.kbps {
		q.kbps = kbps
		go q.listener.OnBitrateWanted(kbps)
	}
}

func (q *videoQueue) next() (airplay.VideoAccessUnit, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for len(q.units) == 0 && !q.closed {
		q.ready.Wait()
	}
	if q.closed {
		return airplay.VideoAccessUnit{}, io.EOF
	}
	unit := q.units[0]
	q.units = q.units[1:]
	return unit, nil
}

func (q *videoQueue) close() {
	q.mu.Lock()
	q.closed = true
	q.ready.Broadcast()
	q.mu.Unlock()
}

type pcmBlock struct {
	data []byte
	at   time.Time
}

type pcmQueue struct {
	ctx    context.Context
	blocks chan pcmBlock
}

func newPCMQueue(ctx context.Context) *pcmQueue {
	return &pcmQueue{ctx: ctx, blocks: make(chan pcmBlock, 32)}
}

func (q *pcmQueue) put(data []byte, _ int, at time.Time) error {
	select {
	case q.blocks <- pcmBlock{data[:len(data)/4*4], at}:
	default: // the TV is not taking it: a gap is better than growing delay
	}
	return nil
}

func (q *pcmQueue) next() ([]byte, time.Time, error) {
	select {
	case b := <-q.blocks:
		return b.data, b.at, nil
	case <-q.ctx.Done():
		return nil, time.Time{}, io.EOF
	}
}
