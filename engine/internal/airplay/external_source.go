package airplay

import (
	"context"
	"io"
	"strings"
	"time"
)

// This file is TrickCast's addition to doubletake: it lets an app hand over
// video and audio it captured and encoded itself (Android's MediaProjection and
// MediaCodec) in place of the desktop capture backends.

// ExternalVideo supplies complete H.264 access units in Annex B form. It
// returns io.EOF, or any other error, when there are no more.
type ExternalVideo func() (VideoAccessUnit, error)

type externalVideoReader struct{ read ExternalVideo }

func (r externalVideoReader) ReadVideoAccessUnit() (VideoAccessUnit, error) { return r.read() }

// NewExternalCapture wraps read as a capture StreamFrames can send. stop is
// called once, when the session no longer wants video; read must then return.
func NewExternalCapture(read ExternalVideo, stop func(), width, height, fps, kbps int) *ScreenCapture {
	return &ScreenCapture{
		stdout:     io.NopCloser(eofReader{}),
		frames:     externalVideoReader{read},
		cancel:     stop,
		waitCh:     make(chan struct{}),
		streamOnly: true,
		format: CaptureFormat{
			Width: width, Height: height, FPS: fps, BitrateKbps: kbps,
			Codec: VideoCodecH264, Encoder: "external", HardwareEncoded: true,
		},
	}
}

type eofReader struct{}

func (eofReader) Read([]byte) (int, error) { return 0, io.EOF }

// NewExternalAudio wraps read, which returns whole 44.1 kHz stereo s16le
// samples and the time the first one was recorded, as an audio capture.
func NewExternalAudio(ctx context.Context, codec AudioCodec, read func() ([]byte, time.Time, error)) (*AudioCapture, error) {
	ctx, cancel := context.WithCancel(ctx)
	capture := &AudioCapture{
		codec: codec, cancel: cancel, waitCh: make(chan struct{}),
		pcmFrames: &nativePCMFrames{read: func() (nativePCMBlock, error) {
			samples, at, err := read()
			return nativePCMBlock{samples: samples, pts: at}, err
		}},
	}
	if codec == AudioCodecAACELD {
		eld, err := newELDEncoder()
		if err != nil {
			cancel()
			return nil, err
		}
		capture.eld = eld
	} else {
		capture.alac = &alacEncoder{}
	}
	go func() {
		<-ctx.Done()
		close(capture.waitCh)
	}()
	return capture, nil
}

var senderName string

// SetSenderName sets the name receivers show while pairing.
func SetSenderName(name string) { senderName = name }

// usesControlPortAudio: the first Apple TV 4K accepts the newer sound setup it
// advertises and then stays silent, but plays sound set up the older way
// (github.com/omarroth/doubletake/issues/66).
func usesControlPortAudio(info *ReceiverInfo) bool {
	return info != nil && strings.EqualFold(info.Model, "AppleTV6,2")
}

// IsH264Key reports whether an Annex B access unit holds an IDR picture.
func IsH264Key(data []byte) bool {
	for _, nal := range splitAnnexBAccessUnit(data) {
		if raw := stripStartCode(nal); len(raw) > 0 && raw[0]&0x1f == 5 {
			return true
		}
	}
	return false
}
