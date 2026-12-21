package gcast

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	mrand "math/rand/v2"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	mirrorApp = "0F5096E8" // the mirroring receiver every Cast device carries for Chrome

	videoPayload, audioPayload = 96, 127
	opusBitrate                = 128000

	keepFrames    = 3 * time.Second
	resendGap     = 20 * time.Millisecond
	reportEvery   = 500 * time.Millisecond
	behindBy      = 500 * time.Millisecond
	rtcpSilence   = 12 * time.Second
	keyframeGap   = 700 * time.Millisecond
	paceBurst     = 12 // packets sent back to back before a short pause
	paceDelay     = time.Millisecond
	audioResync   = 60 * time.Millisecond
	minimumBitate = 700
)

// MirrorConfig is what the phone can send.
type MirrorConfig struct {
	Host          string
	Port          int
	Codec         string // "vp8" or "h264"
	Width, Height int
	FPS, Kbps     int
	Delay         time.Duration
	Audio         bool
	OnBitrate     func(kbps int)
	OnKeyframe    func()
	OnEnded       func(error)
}

// Mirror is one screen mirroring session, shown Delay after capture.
type Mirror struct {
	cfg     MirrorConfig
	channel *channel
	app     *app
	udp     net.Conn
	start   time.Time

	mu           sync.Mutex
	video, audio *stream
	needKey      bool
	lastKeyAsk   time.Time
	kbps         int
	lastCut      time.Time
	lastHeard    time.Time
	audioNext    int64
	audioRunning bool

	ended   chan struct{}
	endOnce sync.Once
}

type sentFrame struct {
	packets [][]byte
	resent  []time.Time
	at      time.Time
}

type stream struct {
	ssrc, receiverSSRC uint32
	payloadType        byte
	rate               int64
	cipher             *frameCipher
	sequence           uint16
	next, acked        int64
	frames             map[int64]*sentFrame
	oldest             int64
	packets, octets    uint32
	heard              bool
}

// StartMirror launches mirroring on the receiver and agrees the streams. The
// returned width, height, fps and bitrate are what the encoder should make.
func StartMirror(ctx context.Context, cfg MirrorConfig) (*Mirror, error) {
	m := &Mirror{cfg: cfg, kbps: cfg.Kbps, needKey: true, ended: make(chan struct{})}
	c, err := dial(ctx, cfg.Host, cfg.Port, m.onMessage)
	if err != nil {
		return nil, fmt.Errorf("could not connect: %w", err)
	}
	m.channel = c
	fail := func(err error) (*Mirror, error) {
		c.stopApp(m.current())
		c.close()
		return nil, err
	}
	launched, err := c.launch(ctx, mirrorApp)
	if err != nil {
		return fail(err)
	}
	m.mu.Lock()
	m.app = launched
	m.mu.Unlock()

	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return fail(err)
	}
	video := &stream{ssrc: 500001 + mrand.Uint32N(500000), payloadType: videoPayload, rate: videoClock, acked: -1, frames: map[int64]*sentFrame{}}
	audio := &stream{ssrc: 1 + mrand.Uint32N(500000), payloadType: audioPayload, rate: audioClock, acked: -1, frames: map[int64]*sentFrame{}}
	crypt, err := newFrameCipher(secret[:16], secret[16:])
	if err != nil {
		return fail(err)
	}
	video.cipher, audio.cipher = crypt, crypt

	reply, err := c.request(ctx, nsWebRTC, launched.transport, "seqNum", m.offer(video.ssrc, audio.ssrc, secret), 12*time.Second)
	if err != nil {
		return fail(err)
	}
	answer, port, err := parseAnswer(reply, video, audio)
	if err != nil {
		return fail(err)
	}
	m.applyLimits(answer)
	m.udp, err = net.Dial("udp", net.JoinHostPort(cfg.Host, strconv.Itoa(port)))
	if err != nil {
		return fail(err)
	}
	if conn, ok := m.udp.(*net.UDPConn); ok {
		_ = conn.SetWriteBuffer(2 << 20)
	}
	m.start = time.Now()
	m.mu.Lock()
	m.video, m.lastHeard = video, m.start
	if audio.receiverSSRC != 0 {
		m.audio = audio
	}
	m.mu.Unlock()
	go m.receive()
	go m.supervise()
	return m, nil
}

func (m *Mirror) current() *app {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.app
}

// Format is the picture the encoder should make.
func (m *Mirror) Format() (codec string, width, height, fps, kbps int) {
	return m.cfg.Codec, m.cfg.Width, m.cfg.Height, m.cfg.FPS, m.cfg.Kbps
}

// HasAudio reports whether the receiver took the sound.
func (m *Mirror) HasAudio() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.audio != nil
}

func (m *Mirror) offer(videoSSRC, audioSSRC uint32, secret []byte) object {
	common := func(index int, kind, codec string, payload int, ssrc uint32, clock int) object {
		return object{
			"index": index, "type": kind, "codecName": codec, "rtpProfile": "cast", "rtpPayloadType": payload,
			"ssrc": ssrc, "targetDelay": m.cfg.Delay.Milliseconds(), "timeBase": fmt.Sprintf("1/%d", clock),
			"aesKey": hex.EncodeToString(secret[:16]), "aesIvMask": hex.EncodeToString(secret[16:]),
			"receiverRtcpEventLog": true,
		}
	}
	video := common(0, "video_source", m.cfg.Codec, videoPayload, videoSSRC, videoClock)
	video["renderMode"] = "video"
	video["maxFrameRate"] = fmt.Sprintf("%d/1000", m.cfg.FPS*1000)
	video["maxBitRate"] = m.cfg.Kbps * 1000
	video["resolutions"] = []object{{"width": m.cfg.Width, "height": m.cfg.Height}}
	streams := []object{video}
	if m.cfg.Audio {
		audio := common(1, "audio_source", "opus", audioPayload, audioSSRC, audioClock)
		audio["bitRate"], audio["sampleRate"], audio["channels"] = opusBitrate, audioClock, 2
		streams = append(streams, audio)
	}
	return object{"type": "OFFER", "offer": object{
		"castMode": "mirroring", "receiverGetStatus": true, "supportedStreams": streams,
	}}
}

func parseAnswer(reply object, video, audio *stream) (object, int, error) {
	if result, ok := reply["result"].(string); reply["type"] != "ANSWER" || ok && result != "ok" {
		reason := ""
		if detail, ok := reply["error"].(map[string]any); ok {
			reason, _ = detail["description"].(string)
		}
		return nil, 0, fmt.Errorf("the TV refused the picture format %s", reason)
	}
	answer, _ := reply["answer"].(map[string]any)
	indexes, _ := answer["sendIndexes"].([]any)
	ssrcs, _ := answer["ssrcs"].([]any)
	if len(indexes) != len(ssrcs) {
		return nil, 0, errors.New("the TV sent an unreadable answer")
	}
	for i, index := range indexes {
		ssrc := uint32(whole(ssrcs[i]))
		if whole(index) == 0 {
			video.receiverSSRC = ssrc
		} else {
			audio.receiverSSRC = ssrc
		}
	}
	port := whole(answer["udpPort"])
	if video.receiverSSRC == 0 || port <= 0 || port > 65535 {
		return nil, 0, errors.New("the TV did not accept the picture")
	}
	return answer, port, nil
}

func (m *Mirror) applyLimits(answer object) {
	constraints, _ := answer["constraints"].(map[string]any)
	video, _ := constraints["video"].(map[string]any)
	size, _ := video["maxDimensions"].(map[string]any)
	if w, h := whole(size["width"]), whole(size["height"]); w > 0 && h > 0 {
		if scale := min(1, float64(w)/float64(m.cfg.Width), float64(h)/float64(m.cfg.Height)); scale < 1 {
			m.cfg.Width = int(float64(m.cfg.Width)*scale) / 2 * 2
			m.cfg.Height = int(float64(m.cfg.Height)*scale) / 2 * 2
		}
	}
	if fps := frameRate(size["frameRate"]); fps >= 1 && fps < float64(m.cfg.FPS) {
		m.cfg.FPS = int(fps)
	}
	if top := whole(video["maxBitRate"]) / 1000; top > 0 && top < m.cfg.Kbps {
		m.cfg.Kbps = max(300, top)
	}
	m.kbps = m.cfg.Kbps
}

// frameRate reads a JSON number or a "30000/1001"-style fraction.
func frameRate(v any) float64 {
	text, ok := v.(string)
	if !ok {
		n, _ := v.(float64)
		return n
	}
	top, bottom, _ := strings.Cut(text, "/")
	n, _ := strconv.ParseFloat(top, 64)
	if d, err := strconv.ParseFloat(bottom, 64); err == nil && d > 0 {
		n /= d
	}
	return n
}

func (m *Mirror) onMessage(namespace, source string, payload object) {
	running := m.current()
	if running == nil {
		return
	}
	switch {
	case namespace == nsReceiver && payload["type"] == "RECEIVER_STATUS":
		if found := findApp(payload, mirrorApp); found == nil || found.session != running.session {
			m.finish(errors.New("mirroring was ended on the TV"))
		}
	case namespace == nsConnection && payload["type"] == "CLOSE" && source == running.transport:
		m.finish(errors.New("mirroring was ended on the TV"))
	}
}

// SendVideo sends one encoded frame captured at `at`.
func (m *Mirror) SendVideo(data []byte, key bool, at time.Time) error {
	m.mu.Lock()
	if m.behind() {
		m.needKey = true
		m.cutBitrate()
	}
	if m.needKey && !key {
		m.askKeyframe()
		m.mu.Unlock()
		return nil
	}
	m.needKey = false
	packets := m.enqueue(m.video, data, key, max(0, m.rtp(at, videoClock)))
	m.mu.Unlock()
	return m.write(packets)
}

// SendAudio sends one Opus packet of `samples` samples recorded at `at`. Its RTP
// time counts samples, and is put right when it strays from the clock.
func (m *Mirror) SendAudio(data []byte, samples int, at time.Time) error {
	m.mu.Lock()
	if m.audio == nil || m.video.next == 0 {
		m.mu.Unlock()
		return nil
	}
	due := m.rtp(at, audioClock)
	drift := time.Duration(due-m.audioNext) * time.Second / audioClock
	if !m.audioRunning || drift > audioResync {
		m.audioNext, m.audioRunning = max(due, m.audioNext), true
	} else if drift < -audioResync {
		m.mu.Unlock() // ahead of the picture: leave this one out
		return nil
	}
	packets := m.enqueue(m.audio, data, true, max(0, m.audioNext))
	m.audioNext += int64(samples)
	m.mu.Unlock()
	return m.write(packets)
}

func (m *Mirror) rtp(at time.Time, rate int64) int64 {
	return int64(at.Sub(m.start)) / 1000 * rate / 1_000_000
}

func (m *Mirror) enqueue(s *stream, data []byte, key bool, rtpTime int64) [][]byte {
	now := time.Now()
	id := s.next
	s.next++
	packets := packetize(s.ssrc, s.payloadType, &s.sequence, uint32(id), uint32(rtpTime), s.cipher.apply(uint32(id), data), key)
	s.frames[id] = &sentFrame{packets: packets, resent: make([]time.Time, len(packets)), at: now}
	for ; s.oldest < id; s.oldest++ {
		if old := s.frames[s.oldest]; old != nil && s.oldest > s.acked && now.Sub(old.at) < keepFrames {
			break
		}
		delete(s.frames, s.oldest)
	}
	s.packets += uint32(len(packets))
	s.octets += uint32(len(data))
	return packets
}

func (m *Mirror) write(packets [][]byte) error {
	for i, p := range packets {
		if i > 0 && i%paceBurst == 0 {
			time.Sleep(paceDelay)
		}
		if _, err := m.udp.Write(p); err != nil {
			select {
			case <-m.ended:
				return err
			default: // a full buffer or a passing Wi-Fi fault: the TV asks again
			}
		}
	}
	return nil
}

// behind: the receiver still lacks a frame it should have shown a while ago.
func (m *Mirror) behind() bool {
	if !m.video.heard {
		return false
	}
	frame := m.video.frames[m.video.acked+1]
	return frame != nil && time.Since(frame.at) > m.cfg.Delay+behindBy
}

func (m *Mirror) askKeyframe() {
	if now := time.Now(); now.Sub(m.lastKeyAsk) > keyframeGap {
		m.lastKeyAsk = now
		go m.cfg.OnKeyframe()
	}
}

func (m *Mirror) cutBitrate() {
	if now := time.Now(); now.Sub(m.lastCut) > 2*time.Second {
		m.lastCut = now
		m.setBitrate(m.kbps * 7 / 10)
	}
}

func (m *Mirror) setBitrate(kbps int) {
	kbps = max(min(minimumBitate, m.cfg.Kbps), min(m.cfg.Kbps, kbps))
	if kbps != m.kbps {
		m.kbps = kbps
		go m.cfg.OnBitrate(kbps)
	}
}

func (m *Mirror) receive() {
	buffer := make([]byte, 2048)
	for {
		n, err := m.udp.Read(buffer)
		if err != nil {
			select {
			case <-m.ended:
				return
			case <-time.After(20 * time.Millisecond):
				continue
			}
		}
		if isRTCP(buffer[:n]) {
			_ = m.write(m.onRTCP(parseRTCP(buffer[:n])))
		}
	}
}

func (m *Mirror) onRTCP(r rtcpReport) [][]byte {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	m.lastHeard = now
	var s *stream
	for _, candidate := range []*stream{m.video, m.audio} {
		if candidate != nil && (r.mediaSSRC == candidate.ssrc || r.mediaSSRC == 0 && r.receiverSSRC == candidate.receiverSSRC) {
			s = candidate
		}
	}
	if s == nil {
		return nil
	}
	if r.keyframeWanted && s == m.video {
		m.askKeyframe()
	}
	if !r.feedback {
		return nil
	}
	s.heard = true
	ack := expand(r.ack, max(0, s.acked))
	if ack >= s.next {
		return nil
	}
	s.acked = max(s.acked, ack)
	whole := map[int64]bool{}
	for _, low := range r.later {
		whole[expand(low, ack)] = true
	}
	var again [][]byte
	for _, lost := range r.losses {
		id := expand(lost.frame, ack)
		frame := s.frames[id]
		if frame == nil || whole[id] {
			continue
		}
		first, last := int(lost.packet), int(lost.packet)
		switch lost.packet {
		case allPackets:
			first, last = 0, len(frame.packets)-1
		case lastPacket:
			first, last = len(frame.packets)-1, len(frame.packets)-1
		}
		for i := first; i <= last && i < len(frame.packets); i++ {
			if now.Sub(frame.resent[i]) >= resendGap && now.Sub(frame.at) >= resendGap {
				frame.resent[i] = now
				again = append(again, frame.packets[i])
			}
		}
	}
	return again
}

func (m *Mirror) supervise() {
	ticker := time.NewTicker(reportEvery)
	defer ticker.Stop()
	raised := time.Now()
	for {
		select {
		case <-m.ended:
			return
		case <-m.channel.closed:
			m.finish(errChannelClosed)
			return
		case now := <-ticker.C:
			m.mu.Lock()
			var reports [][]byte
			for _, s := range []*stream{m.video, m.audio} {
				if s != nil {
					reports = append(reports, senderReport(s.ssrc, ntpTime(now), uint32(m.rtp(now, s.rate)), s.packets, s.octets))
				}
			}
			silent := m.video.next > 0 && now.Sub(m.lastHeard) > rtcpSilence
			if now.Sub(m.lastCut) > 8*time.Second && now.Sub(raised) > 4*time.Second && m.kbps < m.cfg.Kbps {
				raised = now
				m.setBitrate(m.kbps*115/100 + 1)
			}
			m.mu.Unlock()
			_ = m.write(reports)
			if silent {
				m.finish(errors.New("the TV stopped receiving the picture; check that both are on the same Wi-Fi"))
				return
			}
		}
	}
}

func ntpTime(t time.Time) uint64 {
	return uint64(t.Unix()+ntpEpoch)<<32 | uint64(t.Nanosecond())<<32/1_000_000_000
}

// SetVolume sets the TV's volume, 0 to 1.
func (m *Mirror) SetVolume(level float64) error { return m.channel.setVolume(level) }

// Stop ends the session on the receiver.
func (m *Mirror) Stop() { m.finish(nil) }

func (m *Mirror) finish(err error) {
	m.endOnce.Do(func() {
		close(m.ended)
		go func() { // never blocks the channel's reader, whose answer STOP waits for
			if err == nil {
				m.channel.stopApp(m.current())
			}
			m.channel.close()
			if m.udp != nil {
				_ = m.udp.Close()
			}
			m.cfg.OnEnded(err)
		}()
	})
}
