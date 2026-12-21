package gcast

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"io"
	"math/big"
	"net"
	"sync"
	"testing"
	"time"
)

// fakeTV is a Cast receiver good enough to mirror to: it launches the app,
// answers the OFFER, reassembles and decrypts frames, and asks for lost packets.
type fakeTV struct {
	t         *testing.T
	listener  net.Listener
	udp       net.PacketConn
	dropEvery int

	mu      sync.Mutex
	cipher  *frameCipher
	streams map[uint32]*fakeStream
	dropped int
	stopped bool
}

type fakeStream struct {
	receiverSSRC uint32
	parts        map[int64]map[uint16][]byte
	last         map[int64]uint16
	at           map[int64]uint32
	dropped      map[[2]int64]bool
	acked        int64
	frames       [][]byte
	times        []uint32
	count        int
}

func newFakeTV(t *testing.T, dropEvery int) *fakeTV {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	config := &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	tv := &fakeTV{t: t, dropEvery: dropEvery, streams: map[uint32]*fakeStream{}}
	if tv.listener, err = tls.Listen("tcp", "127.0.0.1:0", config); err != nil {
		t.Fatal(err)
	}
	if tv.udp, err = net.ListenPacket("udp", "127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	go tv.serve()
	go tv.media()
	t.Cleanup(func() { _ = tv.listener.Close(); _ = tv.udp.Close() })
	return tv
}

func (tv *fakeTV) port() int { return tv.listener.Addr().(*net.TCPAddr).Port }

func (tv *fakeTV) serve() {
	conn, err := tv.listener.Accept()
	if err != nil {
		return
	}
	head := make([]byte, 4)
	for {
		if _, err := io.ReadFull(conn, head); err != nil {
			return
		}
		body := make([]byte, binary.BigEndian.Uint32(head))
		if _, err := io.ReadFull(conn, body); err != nil {
			return
		}
		m, err := decodeMessage(body)
		if err != nil {
			tv.t.Errorf("message: %v", err)
			return
		}
		var payload object
		_ = json.Unmarshal([]byte(m.payload), &payload)
		if answer := tv.answer(m, payload); answer != nil {
			text, _ := json.Marshal(answer)
			_, _ = conn.Write(message{m.destination, m.source, m.namespace, string(text)}.encode())
		}
	}
}

func (tv *fakeTV) answer(m message, payload object) object {
	apps := []object{{"appId": mirrorApp, "sessionId": "s1", "transportId": "web-1"}}
	switch payload["type"] {
	case "PING":
		return object{"type": "PONG"}
	case "STOP":
		tv.mu.Lock()
		tv.stopped = true
		tv.mu.Unlock()
		apps = nil
		fallthrough
	case "LAUNCH":
		return object{"type": "RECEIVER_STATUS", "requestId": payload["requestId"], "status": object{"applications": apps}}
	case "OFFER":
		tv.mu.Lock()
		defer tv.mu.Unlock()
		offered := payload["offer"].(map[string]any)["supportedStreams"].([]any)
		var indexes, ssrcs []int
		for i, item := range offered {
			s := item.(map[string]any)
			key, _ := hex.DecodeString(s["aesKey"].(string))
			mask, _ := hex.DecodeString(s["aesIvMask"].(string))
			tv.cipher, _ = newFrameCipher(key, mask)
			tv.streams[uint32(whole(s["ssrc"]))] = &fakeStream{
				receiverSSRC: uint32(9000 + i), acked: -1,
				parts: map[int64]map[uint16][]byte{}, last: map[int64]uint16{}, at: map[int64]uint32{}, dropped: map[[2]int64]bool{},
			}
			indexes, ssrcs = append(indexes, whole(s["index"])), append(ssrcs, 9000+i)
		}
		return object{"type": "ANSWER", "result": "ok", "seqNum": payload["seqNum"], "answer": object{
			"udpPort": tv.udp.LocalAddr().(*net.UDPAddr).Port, "sendIndexes": indexes, "ssrcs": ssrcs,
			"constraints": object{"video": object{"maxDimensions": object{"width": 1280, "height": 720, "frameRate": "30/1"}, "maxBitRate": 3000000}},
		}}
	}
	return nil
}

func (tv *fakeTV) media() {
	buffer := make([]byte, 2048)
	for {
		n, from, err := tv.udp.ReadFrom(buffer)
		if err != nil {
			return
		}
		p := bytes.Clone(buffer[:n])
		if isRTCP(p) {
			continue
		}
		tv.mu.Lock()
		ssrc := binary.BigEndian.Uint32(p[8:])
		if s := tv.streams[ssrc]; s != nil {
			tv.packet(s, p)
			_, _ = tv.udp.WriteTo(tv.feedback(s, ssrc), from)
		}
		tv.mu.Unlock()
	}
}

func (tv *fakeTV) packet(s *fakeStream, p []byte) {
	id := expand(p[13], max(0, s.acked))
	part, last := binary.BigEndian.Uint16(p[14:]), binary.BigEndian.Uint16(p[16:])
	s.count++
	if tv.dropEvery > 0 && s.count%tv.dropEvery == 0 && !s.dropped[[2]int64{id, int64(part)}] {
		s.dropped[[2]int64{id, int64(part)}] = true
		tv.dropped++
		return
	}
	if id <= s.acked {
		return
	}
	if s.parts[id] == nil {
		s.parts[id] = map[uint16][]byte{}
	}
	s.parts[id][part], s.last[id], s.at[id] = p[19:], last, binary.BigEndian.Uint32(p[4:])
	for {
		next := s.acked + 1
		if len(s.parts[next]) == 0 || len(s.parts[next]) != int(s.last[next])+1 {
			return
		}
		var data []byte
		for i := range len(s.parts[next]) {
			data = append(data, s.parts[next][uint16(i)]...)
		}
		s.frames = append(s.frames, tv.cipher.apply(uint32(next), data))
		s.times = append(s.times, s.at[next])
		delete(s.parts, next)
		s.acked = next
	}
}

func (tv *fakeTV) feedback(s *fakeStream, ssrc uint32) []byte {
	var losses []byte
	count := 0
	newest := s.acked
	for id := range s.parts {
		newest = max(newest, id)
	}
	for id := s.acked + 1; id <= newest && count < 200; id++ {
		if len(s.parts[id]) == 0 {
			losses, count = append(losses, byte(id), 0xff, 0xff, 0), count+1
			continue
		}
		for part := range int(s.last[id]) + 1 {
			if s.parts[id][uint16(part)] == nil && count < 200 {
				losses, count = append(losses, byte(id), byte(part>>8), byte(part), 0), count+1
			}
		}
	}
	body := binary.BigEndian.AppendUint32(nil, s.receiverSSRC)
	body = binary.BigEndian.AppendUint32(body, ssrc)
	body = append(append(body, "CAST"...), byte(s.acked), byte(count), 0x01, 0x90)
	body = append(body, losses...)
	return append([]byte{0x8f, 206, byte(len(body) / 4 >> 8), byte(len(body) / 4)}, body...)
}

func testMirror(t *testing.T, dropEvery int) {
	tv := newFakeTV(t, dropEvery)
	ended := make(chan error, 1)
	m, err := StartMirror(context.Background(), MirrorConfig{
		Host: "127.0.0.1", Port: tv.port(), Codec: "vp8", Width: 1920, Height: 1080, FPS: 60, Kbps: 8000,
		Delay: 400 * time.Millisecond, Audio: true,
		OnBitrate: func(int) {}, OnKeyframe: func() {}, OnEnded: func(err error) { ended <- err },
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, w, h, fps, kbps := m.Format(); w != 1280 || h != 720 || fps != 30 || kbps != 3000 {
		t.Errorf("the TV's limits were not kept: %dx%d %d fps %d kbps", w, h, fps, kbps)
	}
	if !m.HasAudio() {
		t.Error("no sound")
	}
	_ = m.SendVideo([]byte("a delta before any keyframe"), false, time.Now())
	var video, audio [][]byte
	for i := range 60 {
		size := 6000
		if i%30 == 0 {
			size = 90000
		}
		frame := make([]byte, size)
		_, _ = rand.Read(frame)
		video = append(video, frame)
		_ = m.SendVideo(frame, i%30 == 0, time.Now())
		sound := []byte{byte(i), 1, 2, 3}
		audio = append(audio, sound)
		_ = m.SendAudio(sound, 960, time.Now())
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(300 * time.Millisecond)
	m.Stop()
	if err := <-ended; err != nil {
		t.Errorf("ended with %v", err)
	}
	tv.mu.Lock()
	defer tv.mu.Unlock()
	if !tv.stopped {
		t.Error("the receiver app was left running")
	}
	if dropEvery > 0 && tv.dropped == 0 {
		t.Error("nothing was dropped")
	}
	for _, s := range tv.streams {
		want := video
		if s.receiverSSRC == 9001 {
			want = audio
			for i := 1; i < len(s.times); i++ {
				if step := s.times[i] - s.times[i-1]; step < 960 || step > 5000 {
					t.Errorf("sound time jumps by %d", step)
				}
			}
		}
		if len(s.frames) != len(want) {
			t.Errorf("stream %d: %d frames arrived, want %d", s.receiverSSRC, len(s.frames), len(want))
			continue
		}
		for i := range want {
			if !bytes.Equal(s.frames[i], want[i]) {
				t.Fatalf("stream %d frame %d differs", s.receiverSSRC, i)
			}
		}
	}
}

func TestMirror(t *testing.T)               { testMirror(t, 0) }
func TestMirrorWithPacketLoss(t *testing.T) { testMirror(t, 15) }

func TestMessageRoundTrip(t *testing.T) {
	want := message{"sender-0", "receiver-0", nsReceiver, `{"type":"LAUNCH","text":"` + string(bytes.Repeat([]byte("x"), 300)) + `"}`}
	got, err := decodeMessage(want.encode()[4:])
	if err != nil || got != want {
		t.Fatalf("%+v, %v", got, err)
	}
	if _, err := decodeMessage([]byte{0x12, 0xff, 0xff, 0xff, 0xff, 0x0f}); err == nil {
		t.Error("a truncated message was accepted")
	}
}

func TestExpand(t *testing.T) {
	for _, c := range []struct {
		low  byte
		near int64
		want int64
	}{{5, 3, 5}, {255, 256, 255}, {2, 254, 258}, {250, 260, 250}, {0, 0, 0}} {
		if got := expand(c.low, c.near); got != c.want {
			t.Errorf("expand(%d, %d) = %d, want %d", c.low, c.near, got, c.want)
		}
	}
}
