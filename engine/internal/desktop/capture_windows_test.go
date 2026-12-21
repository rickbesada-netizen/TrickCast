//go:build no_gstreamer && cgo

package desktop

import (
	"encoding/base64"
	"encoding/binary"
	"fmt"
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
