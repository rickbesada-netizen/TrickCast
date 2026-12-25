package remote

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

type tester struct {
	t *testing.T
	h *Hub
}

func (x tester) until(what string, ok func(State) bool) State {
	x.t.Helper()
	for range 150 {
		if s := x.h.snapshot(); ok(s) {
			return s
		}
		time.Sleep(100 * time.Millisecond)
	}
	text, _ := json.Marshal(x.h.snapshot())
	x.t.Fatalf("never happened: %s\n%s\n%v", what, text, told(x.t))
	return State{}
}

func (x tester) do(c Command) {
	x.t.Helper()
	if err := x.h.Do(c); err != nil {
		x.t.Fatalf("%+v: %v", c, err)
	}
}

func told(t *testing.T) []string {
	response, err := http.Get("http://127.0.0.1:8999/log")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var list [][]any
	if err := json.NewDecoder(response.Body).Decode(&list); err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, l := range list {
		lines = append(lines, strings.TrimSuffix(strings.TrimPrefix(fmt.Sprint(l), "["), "]"))
	}
	return lines
}

func (x tester) heard(want ...string) {
	x.t.Helper()
	var lines []string
	for range 50 {
		lines = told(x.t)
		missing := ""
		for _, w := range want {
			if !slices.Contains(lines, w) {
				missing = w
			}
		}
		if missing == "" {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	x.t.Fatalf("the TV was not told all of %q:\n%s", want, strings.Join(lines, "\n"))
}

func open(t *testing.T, folder string) tester {
	h := New(folder, "Test phone", nil)
	t.Cleanup(h.Close)
	return tester{t, h}
}

// Needs tools/test_tv.py running.
func needTVs(t *testing.T) {
	if os.Getenv("TRICKCAST_TEST_TVS") == "" {
		t.Skip("set TRICKCAST_TEST_TVS with tools/test_tv.py running")
	}
}

func TestGoogleTV(t *testing.T) {
	needTVs(t)
	folder := t.TempDir()
	x := open(t, folder)
	x.do(Command{Do: "add", Text: "127.0.0.2"})
	x.until("a code is wanted", func(s State) bool { return s.Phase == "code" && s.TVs[0].Name == "Lounge TV" })
	x.do(Command{Do: "code", Text: "00zz00"})
	x.until("a wrong code is explained", func(s State) bool { return s.Phase == "code" && s.Error != "" })
	code := ""
	for _, l := range told(t) {
		if c, ok := strings.CutPrefix(l, "android code "); ok {
			code = c
		}
	}
	x.do(Command{Do: "code", Text: strings.ToLower(code)})
	s := x.until("ready", func(s State) bool { return s.Phase == "ready" && s.Volume != nil })
	if s.Volume.Level != 12 || !s.Can.Voice || s.Error != "" || len(s.Apps) == 0 {
		t.Fatalf("%+v", s)
	}
	x.do(Command{Do: "key", Name: "volup"})
	x.until("the volume went up", func(s State) bool { return s.Volume.Level == 13 })
	x.do(Command{Do: "key", Name: "ok", How: "hold"})
	x.do(Command{Do: "text", Text: "héllo"})
	x.do(Command{Do: "open", ID: "https://www.youtube.com"})
	x.do(Command{Do: "key", Name: "power"})
	x.heard("android pairing Test phone", "android key VOLUME_UP SHORT", "android key DPAD_CENTER START_LONG", "android key DPAD_CENTER END_LONG",
		"android text héllo 41 7 5", "android open https://www.youtube.com", "android key POWER SHORT")

	v := x.h.current().connected().(voiced)
	if err := v.voiceStart(t.Context()); err != nil {
		t.Fatal(err)
	}
	for range 5 {
		if err := v.voiceSound(make([]byte, 5000)); err != nil {
			t.Fatal(err)
		}
	}
	if err := v.voiceEnd(); err != nil {
		t.Fatal(err)
	}
	x.heard("android voice begin 5", "android voice end 28192") // 10000, 10000, then 5000 filled up to 8192

	x.h.Close()
	y := open(t, folder)
	y.until("it comes back without pairing", func(s State) bool { return s.Phase == "ready" })
}

func TestSamsung(t *testing.T) {
	needTVs(t)
	folder := t.TempDir()
	x := open(t, folder)
	x.do(Command{Do: "add", Text: "127.0.0.3"})
	x.until("it asks to be allowed", func(s State) bool { return s.Phase == "allow" })
	x.until("ready", func(s State) bool { return s.Phase == "ready" && s.TVs[0].Name == "Bedroom" })
	x.do(Command{Do: "key", Name: "home"})
	x.do(Command{Do: "key", Name: "ok", How: "hold"})
	x.do(Command{Do: "text", Text: "héllo"})
	x.do(Command{Do: "open", ID: "3201907018807,11101200001"})
	x.heard("samsung asked Test phone false", "samsung key KEY_HOME Click", "samsung key KEY_ENTER Press", "samsung key KEY_ENTER Release",
		"samsung text héllo", "samsung open 11101200001")
	x.h.Close()
	y := open(t, folder)
	y.until("ready again", func(s State) bool { return s.Phase == "ready" })
	y.heard("samsung asked Test phone true")
}

func TestLG(t *testing.T) {
	needTVs(t)
	x := open(t, t.TempDir())
	x.do(Command{Do: "add", Text: "127.0.0.4"})
	x.until("it asks to be allowed", func(s State) bool { return s.Phase == "allow" })
	s := x.until("ready", func(s State) bool {
		return s.Phase == "ready" && s.Volume != nil && len(s.Apps) == 3 && s.TVs[0].Model != ""
	})
	if s.Apps[0].Name != "YouTube" || s.Volume.Level != 9 || !s.Can.Pointer {
		t.Fatalf("%+v", s)
	}
	x.do(Command{Do: "key", Name: "left"})
	x.do(Command{Do: "touch", Name: "move", DX: 5, DY: -3})
	x.do(Command{Do: "touch", Name: "click"})
	x.do(Command{Do: "text", Text: "héllo"})
	x.do(Command{Do: "open", ID: "netflix"})
	x.heard("lg type:button name:LEFT", "lg type:move dx:5 dy:-3 down:0", "lg type:click", "lg com.webos.service.ime/insertText map[replace:0 text:héllo]",
		"lg system.launcher/launch map[id:netflix]")
	x.do(Command{Do: "key", Name: "power"})
	x.heard("lg system/turnOff map[]")
	x.until("it comes back", func(s State) bool { return s.Phase == "connecting" })
	x.until("it comes back", func(s State) bool { return s.Phase == "ready" })
	x.heard("lg register lgkey")
}

func TestRoku(t *testing.T) {
	needTVs(t)
	x := open(t, t.TempDir())
	x.do(Command{Do: "add", Text: "127.0.0.5"})
	s := x.until("ready", func(s State) bool { return s.Phase == "ready" })
	if s.TVs[0].Name != "Kitchen" || len(s.Apps) != 2 || s.Apps[0].Name != "YouTube" {
		t.Fatalf("%+v", s)
	}
	x.do(Command{Do: "key", Name: "ok"})
	x.do(Command{Do: "text", Text: "a é"})
	x.do(Command{Do: "open", ID: "12"})
	x.heard("roku POST /keypress/Select", "roku POST /keypress/Lit_a", "roku POST /keypress/Lit_%20", "roku POST /keypress/Lit_%C3%A9", "roku POST /launch/12")
}

func TestNobodyThere(t *testing.T) {
	x := open(t, t.TempDir())
	if err := x.h.Do(Command{Do: "add", Text: "127.0.0.9"}); err == nil {
		t.Fatal("found a TV that is not there")
	}
	if err := x.h.Do(Command{Do: "key", Name: "ok"}); err == nil {
		t.Fatal("pressed a button on no TV")
	}
}

type flash struct {
	frequency int
	pattern   string
}

func (f *flash) Transmit(frequency int, pattern string) error {
	f.frequency, f.pattern = frequency, pattern
	return nil
}

func TestInfrared(t *testing.T) {
	light := &flash{}
	h := New(t.TempDir(), "Test phone", light)
	t.Cleanup(h.Close)
	x := tester{t, h}
	x.do(Command{Do: "infrared", Text: "LG"})
	x.until("ready", func(s State) bool { return s.Phase == "ready" })
	x.do(Command{Do: "key", Name: "power"})
	if light.frequency != 38000 || !strings.HasPrefix(light.pattern, "9000,4500,560,560,560,560,560,1690,") {
		t.Fatalf("%+v", light)
	}
	for _, b := range irBrands {
		for name, code := range b.codes {
			_, times := irPattern(b.protocol, b.address, code, 1)
			total := 0
			for _, n := range times {
				if n <= 0 {
					t.Fatalf("%s %s: %v", b.name, name, times)
				}
				total += n
			}
			if len(times)%2 != 0 || len(times) < 24 || total > 1_900_000 { // Android's limit is two seconds
				t.Fatalf("%s %s: %d times, %d µs", b.name, name, len(times), total)
			}
		}
	}
}

// Known presses, written out by hand from the published protocols.
func TestInfraredBits(t *testing.T) {
	bits := func(protocol string, address, code uint32, from, count, one int) string {
		_, times := irPattern(protocol, address, code, 0)
		out := ""
		for i := range count {
			if times[from+2*i] == one {
				out += "1"
			} else {
				out += "0"
			}
		}
		return out
	}
	for _, c := range []struct{ what, got, want string }{
		{"LG power 20DF10EF", bits("nec", 4, 8, 3, 32, 1690), "00100000110111110001000011101111"},
		{"Samsung power E0E040BF", bits("samsung", 7, 2, 3, 32, 1650), "11100000111000000100000010111111"},
		{"Panasonic power 40040100BCBD", bits("kaseikyo", 0x200280, 0x3D0, 3, 48, 1296), "010000000000010000000001000000001011110010111101"},
		{"Sony power A90", bits("sirc", 1, 0x15, 2, 12, 1200), "101010010000"},
		{"TCL power F2A0D5", bits("rca", 0xF, 0x54, 3, 24, 2000), "111100101010000011010101"},
	} {
		if c.got != c.want {
			t.Errorf("%s: %s, not %s", c.what, c.got, c.want)
		}
	}
	// Philips power, 000C with the toggle at 0, as light (1) and dark (0) units of 444 µs.
	_, times := irPattern("rc6", 0, 0x0C, 0)
	units := ""
	for i, n := range times[:len(times)-1] {
		units += strings.Repeat(string("10"[i%2]), n/444)
	}
	want := "11111100" + "10" + "010101" + "0011" + strings.Repeat("01", 12) + "1010" + "0101"
	if strings.TrimRight(units, "0") != strings.TrimRight(want, "0") {
		t.Errorf("Philips power: %s, not %s", units, want)
	}
}

func TestSharingNeedsTheCode(t *testing.T) {
	x := open(t, t.TempDir())
	x.do(Command{Do: "share", On: true})
	s := x.h.snapshot()
	if s.Share == nil {
		t.Fatal("not shared")
	}
	address := fmt.Sprintf("http://127.0.0.1:%d", x.h.sharing.port)
	jar := map[string]string{}
	call := func(method, path, body string, header map[string]string) (int, string) {
		t.Helper()
		request, _ := http.NewRequest(method, address+path, strings.NewReader(body))
		for k, v := range header {
			if k == "Host" {
				request.Host = v
			}
			request.Header.Set(k, v)
		}
		if c := jar["trickcast"]; c != "" {
			request.AddCookie(&http.Cookie{Name: "trickcast", Value: c})
		}
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		for _, c := range response.Cookies() {
			jar[c.Name] = c.Value
		}
		text, _ := io.ReadAll(response.Body)
		return response.StatusCode, string(text)
	}
	form := map[string]string{"Content-Type": "application/x-www-form-urlencoded"}
	if code, _ := call("GET", "/state", "", nil); code != 403 {
		t.Fatal("the state is open to anyone", code)
	}
	if code, _ := call("POST", "/do", `{"do":"search"}`, map[string]string{"X-TrickCast": "1"}); code != 403 {
		t.Fatal("commands are open to anyone", code)
	}
	first := s.Share.Code
	for range 10 {
		call("POST", "/join", "code=x", form)
	}
	if x.h.snapshot().Share.Code == first || jar["trickcast"] != "" {
		t.Fatal("guessing does not change the code")
	}
	if code, _ := call("POST", "/join", "code="+x.h.snapshot().Share.Code, form); code != 303 {
		t.Fatal("the right code does not work", code)
	}
	if _, text := call("GET", "/", "", nil); !bytes.Equal([]byte(text), page) {
		t.Fatal("no remote after the code")
	}
	if code, _ := call("POST", "/do", `{"do":"search"}`, nil); code != 403 {
		t.Fatal("another site could send commands", code)
	}
	if code, _ := call("POST", "/do", `{"do":"search"}`, map[string]string{"X-TrickCast": "1"}); code != 204 {
		t.Fatal("a joined device cannot send commands", code)
	}
	if code, _ := call("POST", "/do", `{"do":"share","on":false}`, map[string]string{"X-TrickCast": "1"}); code != 403 {
		t.Fatal("a guest can change sharing", code)
	}
	if code, _ := call("GET", "/", "", map[string]string{"Host": "evil.example:1"}); code != 403 {
		t.Fatal("another name for this address works", code)
	}
}
