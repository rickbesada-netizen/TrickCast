//go:build no_gstreamer

package desktop

/*
#cgo CFLAGS: -O2
#cgo LDFLAGS: -Wl,-Bstatic -lvpx -lopus -lssp -lwinpthread -Wl,-Bdynamic -lgdi32 -luser32
#include <stdint.h>
#include <opus/opus.h>
typedef struct TCScreen TCScreen;
TCScreen *tc_screen_open(int width, int height, int fps, int kbps, int threads);
void tc_screen_close(TCScreen *s);
int tc_screen_bitrate(TCScreen *s, int kbps);
int tc_screen_frame(TCScreen *s, int64_t pts, int64_t duration, int force_key, const void **data, int *key);
OpusEncoder *tc_opus_open(int bitrate);
*/
import "C"

import (
	"context"
	"encoding/binary"
	"errors"
	"log"
	"runtime"
	"sync/atomic"
	"time"
	"unsafe"

	"doubletake/internal/airplay"
)

// Video is a running screen capture.
type Video struct {
	cancel   context.CancelFunc
	key      atomic.Bool
	kbps     atomic.Int32
	h264     *airplay.ScreenCapture
	finished chan struct{}
}

// Frame takes one encoded picture and how long ago it was captured.
type Frame func(data []byte, key bool, age time.Duration)

// StartVideo captures the main screen as "vp8" or "h264". H.264 keyframes carry
// their own parameter sets. onFailure hears if it stops by itself.
func StartVideo(codec string, width, height, fps, kbps int, frame Frame, onFailure func(error)) (*Video, error) {
	ctx, cancel := context.WithCancel(context.Background())
	v := &Video{cancel: cancel, finished: make(chan struct{})}
	if codec == "h264" {
		capture, err := airplay.StartDesktopVideo(ctx, width, height, fps, kbps)
		if err != nil {
			cancel()
			return nil, err
		}
		v.h264 = capture
		go func() {
			defer close(v.finished)
			defer capture.Stop()
			for {
				unit, err := capture.ReadVideoAccessUnit()
				if err != nil {
					if ctx.Err() == nil {
						onFailure(err)
					}
					return
				}
				frame(unit.AnnexB, airplay.IsH264Key(unit.AnnexB), time.Since(unit.PTS))
			}
		}()
		return v, nil
	}
	v.kbps.Store(int32(kbps))
	started := make(chan error, 1)
	go v.runVP8(ctx, width, height, fps, kbps, frame, onFailure, started)
	if err := <-started; err != nil {
		cancel()
		return nil, err
	}
	return v, nil
}

func (v *Video) runVP8(ctx context.Context, width, height, fps, kbps int, frame Frame, onFailure func(error), started chan<- error) {
	defer close(v.finished)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	threads := max(1, min(4, runtime.NumCPU()/2))
	screen := C.tc_screen_open(C.int(width), C.int(height), C.int(fps), C.int(kbps), C.int(threads))
	if screen == nil {
		started <- errors.New("the screen could not be captured")
		return
	}
	defer C.tc_screen_close(screen)
	started <- nil
	begin, current := time.Now(), kbps
	tick := time.NewTicker(time.Second / time.Duration(fps))
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if wanted := int(v.kbps.Load()); wanted != current {
			current = wanted
			C.tc_screen_bitrate(screen, C.int(current))
		}
		force := C.int(0)
		asked := v.key.Swap(false)
		if asked {
			force = 1
		}
		at := time.Now()
		var data unsafe.Pointer
		var key C.int
		n := C.tc_screen_frame(screen, C.int64_t(at.Sub(begin).Microseconds()*9/100), C.int64_t(90000/fps), force, &data, &key)
		if n < 0 {
			onFailure(errors.New("the video encoder stopped"))
			return
		}
		if n == 0 {
			if asked {
				v.key.Store(true)
			}
			continue
		}
		frame(C.GoBytes(data, C.int(n)), key != 0, time.Since(at))
	}
}

// RequestKeyframe makes the next frame a whole picture.
func (v *Video) RequestKeyframe() {
	if v.h264 != nil {
		_ = v.h264.RequestKeyFrame()
		return
	}
	v.key.Store(true)
}

// SetBitrate changes the encoder's rate.
func (v *Video) SetBitrate(kbps int) {
	if v.h264 != nil {
		_ = v.h264.SetBitrateKbps(kbps)
		return
	}
	v.kbps.Store(int32(kbps))
}

// Stop ends the capture.
func (v *Video) Stop() {
	v.cancel()
	if v.h264 != nil {
		v.h264.Stop()
	}
	<-v.finished
}

var openSound = airplay.OpenDesktopSound // replaced in tests

// StartSound records what the computer plays and passes it on as 44.1 kHz PCM or
// 20 ms Opus packets at 48 kHz. The returned function stops it.
func StartSound(opus bool, sound func(data []byte, samples int, age time.Duration)) (func(), error) {
	ctx, cancel := context.WithCancel(context.Background())
	read, stop, err := openSound(ctx)
	if err != nil {
		cancel()
		return nil, err
	}
	var encoder *C.OpusEncoder
	if opus {
		if encoder = C.tc_opus_open(128000); encoder == nil {
			stop()
			cancel()
			return nil, errors.New("the sound encoder did not start")
		}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if encoder != nil {
			defer C.opus_encoder_destroy(encoder)
		}
		const frameSamples = 960
		scale := newResampler()
		var pending []int16
		packet := make([]byte, 4000)
		for {
			block, at, err := read()
			if err != nil {
				if ctx.Err() == nil {
					log.Printf("the computer's sound stopped: %v", err)
				}
				return
			}
			if encoder == nil {
				sound(block, len(block)/4, time.Since(at))
				continue
			}
			samples := make([]int16, len(block)/2)
			for i := range samples {
				samples[i] = int16(binary.LittleEndian.Uint16(block[2*i:]))
			}
			// The first pending sample is this much older than the block's first.
			at = at.Add(-time.Duration(len(pending)/2) * time.Second / 48000)
			pending = append(pending, scale.push(samples)...)
			for len(pending) >= 2*frameSamples {
				n := C.opus_encode(encoder, (*C.opus_int16)(unsafe.Pointer(&pending[0])), frameSamples, (*C.uchar)(unsafe.Pointer(&packet[0])), C.opus_int32(len(packet)))
				if n > 0 {
					sound(packet[:n], frameSamples, time.Since(at))
				}
				pending = append(pending[:0], pending[2*frameSamples:]...)
				at = at.Add(20 * time.Millisecond)
			}
		}
	}()
	return func() {
		cancel()
		stop()
		<-done
	}, nil
}
