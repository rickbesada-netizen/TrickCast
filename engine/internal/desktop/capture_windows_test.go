//go:build no_gstreamer && cgo

package desktop

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"testing"
	"time"
)

// Captures the real screen in both formats.
func TestCapture(t *testing.T) {
	for _, codec := range []string{"vp8", "h264"} {
		type picture struct {
			data []byte
			key  bool
		}
		frames := make(chan picture, 200)
		video, err := StartVideo(codec, 1280, 720, 30, 3000, func(data []byte, key bool, age time.Duration) {
			if age < 0 || age > time.Second {
				t.Errorf("%s frame is %v old", codec, age)
			}
			select {
			case frames <- picture{data, key}:
			default:
			}
		}, func(err error) { t.Error(err) })
		if err != nil {
			t.Fatalf("%s: %v", codec, err)
		}
		time.Sleep(1500 * time.Millisecond)
		before := len(frames)
		video.SetBitrate(1500)
		video.RequestKeyframe()
		time.Sleep(700 * time.Millisecond)
		video.Stop()
		first := <-frames
		if !first.key || before < 20 {
			t.Errorf("%s: starts with a keyframe: %v; %d frames in 1.5 s", codec, first.key, before)
		}
		asked := false
		for i := 1; len(frames) > 0; i++ {
			asked = (<-frames).key && i >= before || asked
		}
		if !asked {
			t.Errorf("%s: no keyframe when asked for one", codec)
		}
		if codec == "vp8" && os.Getenv("SHOW_FRAME") != "" {
			ivf := append([]byte("DKIF\x00\x00\x20\x00VP80"), 0, 5, 0xd0, 2)
			for _, n := range []uint32{30, 1, 1, 0, uint32(len(first.data)), 0, 0} {
				ivf = binary.LittleEndian.AppendUint32(ivf, n)
			}
			fmt.Printf("FRAME %s\n", base64.StdEncoding.EncodeToString(append(ivf, first.data...)))
		}
	}
}

func TestSound(t *testing.T) {
	for _, opus := range []bool{false, true} {
		var samples int
		stop, err := StartSound(opus, func(data []byte, n int, age time.Duration) { samples += n })
		if err != nil {
			t.Skipf("no sound output on this computer: %v", err)
		}
		time.Sleep(1200 * time.Millisecond)
		stop()
		if samples < 35000 {
			t.Errorf("opus %v: %d samples in 1.2 s", opus, samples)
		}
	}
}

// The path to a Chromecast, from a made-up recording: a second of a tone becomes
// fifty Opus packets, each timed 20 ms after the last.
func TestOpus(t *testing.T) {
	real := openSound
	defer func() { openSound = real }()
	start, block := time.Now(), 0
	openSound = func(ctx context.Context) (func() ([]byte, time.Time, error), func(), error) {
		return func() ([]byte, time.Time, error) {
			if block == 100 {
				<-ctx.Done()
				return nil, time.Time{}, ctx.Err()
			}
			pcm := make([]byte, 441*4)
			for i := 0; i < 441; i++ {
				v := uint16(int16(8000 * math.Sin(2*math.Pi*440*float64(block*441+i)/44100)))
				binary.LittleEndian.PutUint16(pcm[4*i:], v)
				binary.LittleEndian.PutUint16(pcm[4*i+2:], v)
			}
			at := start.Add(time.Duration(block) * 10 * time.Millisecond)
			block++
			return pcm, at, nil
		}, func() {}, nil
	}
	type packet struct {
		size, samples int
		at            time.Time
	}
	packets := make(chan packet, 200)
	stop, err := StartSound(true, func(data []byte, samples int, age time.Duration) {
		packets <- packet{len(data), samples, time.Now().Add(-age)}
	})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	stop()
	if n := len(packets); n != 49 && n != 50 {
		t.Fatalf("%d packets", n)
	}
	for i := 0; len(packets) > 0; i++ {
		p := <-packets
		want := start.Add(time.Duration(i) * 20 * time.Millisecond)
		if off := p.at.Sub(want).Abs(); off > 5*time.Millisecond || p.samples != 960 || p.size < 100 {
			t.Errorf("packet %d: %d bytes, %d samples, %v off", i, p.size, p.samples, off)
		}
	}
}
