//go:build !windows || !no_gstreamer || !cgo

package desktop

import (
	"errors"
	"time"
)

// Only Windows can capture; elsewhere the app's window still opens, for work on it.

type Video struct{}
type Frame func(data []byte, key bool, age time.Duration)

var errOnlyWindows = errors.New("TrickCast for computers captures the screen on Windows only")

func StartVideo(string, int, int, int, int, Frame, func(error)) (*Video, error) {
	return nil, errOnlyWindows
}
func (*Video) RequestKeyframe() {}
func (*Video) SetBitrate(int)   {}
func (*Video) Stop()            {}

func StartSound(bool, func([]byte, int, time.Duration)) (func(), error) { return nil, errOnlyWindows }
