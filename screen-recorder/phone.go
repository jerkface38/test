package main

// The phone's side of Phone and Screen Recorder. The phone opens a page from this PC over the
// home network (HTTPS with our own certificate: browsers only hand out the camera on HTTPS).
// Live picture: WebRTC straight from the phone to the PC's page. The good copy: the phone
// records by itself and sends the file over in pieces, so a hiccup in the Wi-Fi costs nothing.

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

type phoneMsg struct {
	Seq  int64           `json:"seq"`
	Data json.RawMessage `json:"data"`
}

// phoneBox is a mailbox one side reads with long polling.
type phoneBox struct {
	mu   sync.Mutex
	seq  int64
	msgs []phoneMsg
	wake chan struct{}
}

func (b *phoneBox) put(data []byte) {
	b.mu.Lock()
	b.seq++
	b.msgs = append(b.msgs, phoneMsg{b.seq, append(json.RawMessage(nil), data...)})
	if len(b.msgs) > 300 {
		b.msgs = b.msgs[len(b.msgs)-300:]
	}
	if b.wake != nil {
		close(b.wake)
		b.wake = nil
	}
	b.mu.Unlock()
}

// after returns the messages newer than n, waiting for one. n < 0 only tells the position.
func (b *phoneBox) after(n int64, wait time.Duration, gone <-chan struct{}) ([]phoneMsg, int64) {
	end := time.NewTimer(wait)
	defer end.Stop()
	for {
		b.mu.Lock()
		var out []phoneMsg
		for _, m := range b.msgs {
			if n >= 0 && m.Seq > n {
				out = append(out, m)
			}
		}
		if len(out) > 0 || n < 0 || n > b.seq { // n > seq: the program was restarted
			defer b.mu.Unlock()
			return out, b.seq
		}
		if b.wake == nil {
			b.wake = make(chan struct{})
		}
		w, seq := b.wake, b.seq
		b.mu.Unlock()
		select {
		case <-w:
		case <-end.C:
			return nil, seq
		case <-gone:
			return nil, seq
		}
	}
}

type phoneTake struct {
	id        string
	dir       string
	f         *os.File
	path      string
	next      int
	bytes     int64
	phoneAt   float64 // when each video starts, in this PC's milliseconds
	screenAt  float64
	hasScreen bool
	closed    bool
	last      time.Time
}

type phoneLink struct {
	app   *App
	token string
	port  int
	err   string
	toPC  phoneBox
	toDev phoneBox
	mu    sync.Mutex
	seen  time.Time
	take  *phoneTake
}

type phoneKeep struct {
	Token, Cert, Key string
	IPs              []string
}

// lanIPs lists this PC's addresses on the home network, the one used for the internet first.
var testIPs []string // the test build uses 127.0.0.1

func lanIPs() []string {
	out := append([]string(nil), testIPs...)
	add := func(ip net.IP) {
		if ip = ip.To4(); ip == nil || ip.IsLoopback() || !ip.IsPrivate() {
			return
		}
		for _, o := range out {
			if o == ip.String() {
				return
			}
		}
		out = append(out, ip.String())
	}
	if c, err := net.Dial("udp4", "192.0.2.1:9"); err == nil { // nothing is sent; it only picks the way out
		add(c.LocalAddr().(*net.UDPAddr).IP)
		c.Close()
	}
	ifs, _ := net.Interfaces()
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 {
			continue
		}
		as, _ := i.Addrs()
		for _, a := range as {
			if n, ok := a.(*net.IPNet); ok {
				add(n.IP)
			}
		}
	}
	return out
}

func newCert(ips []string) (certPEM, keyPEM string, err error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", "", err
	}
	serial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	t := x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "Phone and Screen Recorder on your PC"},
		NotBefore: time.Now().Add(-24 * time.Hour), NotAfter: time.Now().AddDate(2, 0, 0),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, BasicConstraintsValid: true}
	for _, ip := range ips {
		t.IPAddresses = append(t.IPAddresses, net.ParseIP(ip))
	}
	der, err := x509.CreateCertificate(rand.Reader, &t, &t, &key.PublicKey, key)
	if err != nil {
		return "", "", err
	}
	kb, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return "", "", err
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})), string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb})), nil
}

// startPhone opens the page for the phone. The address and certificate stay the same between
// starts, so the phone only has to be told once that it may trust this PC.
func (a *App) startPhone() {
	if appMode != "phone" {
		return
	}
	p := &phoneLink{app: a}
	a.phone = p
	file := filepath.Join(a.dataDir, "phone.json")
	var k phoneKeep
	if b, err := os.ReadFile(file); err == nil {
		_ = json.Unmarshal(b, &k)
	}
	ips := lanIPs()
	have := strings.Join(k.IPs, " ") + " "
	fresh := k.Cert == "" || k.Token == ""
	for _, ip := range ips {
		if !strings.Contains(have, ip+" ") {
			fresh = true
			k.IPs = append(k.IPs, ip)
		}
	}
	pair, err := tls.X509KeyPair([]byte(k.Cert), []byte(k.Key))
	if err == nil {
		if c, e := x509.ParseCertificate(pair.Certificate[0]); e != nil || time.Until(c.NotAfter) < 30*24*time.Hour {
			fresh = true
		}
	}
	if fresh || err != nil {
		if k.Token == "" {
			k.Token = newToken()
		}
		if k.Cert, k.Key, err = newCert(k.IPs); err == nil {
			pair, err = tls.X509KeyPair([]byte(k.Cert), []byte(k.Key))
		}
		if err != nil {
			p.err = "The secure page for the phone couldn't be made: " + err.Error()
			return
		}
		b, _ := json.Marshal(k)
		_ = os.WriteFile(file, b, 0o600)
	}
	p.token = k.Token
	ln, err := net.Listen("tcp4", fmt.Sprintf(":%d", fixedPort+1))
	if err != nil {
		if ln, err = net.Listen("tcp4", ":0"); err != nil {
			p.err = "The phone page couldn't be opened: " + err.Error()
			return
		}
	}
	p.port = ln.Addr().(*net.TCPAddr).Port
	srv := &http.Server{Handler: p.handler(), ReadHeaderTimeout: 10 * time.Second, ErrorLog: log.New(io.Discard, "", 0),
		TLSConfig: &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12}}
	go func() { log.Println("phone page:", srv.ServeTLS(ln, "", "")) }()
	log.Printf("phone page on port %d, addresses %v", p.port, ips)
}

func nowMS() float64 { return float64(time.Now().UnixMicro()) / 1000 }

func (p *phoneLink) poll(b *phoneBox, w http.ResponseWriter, r *http.Request) {
	n, err := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	if err != nil {
		n = -1
	}
	msgs, seq := b.after(n, 15*time.Second, r.Context().Done())
	if msgs == nil {
		msgs = []phoneMsg{}
	}
	writeJSON(w, map[string]any{"msgs": msgs, "seq": seq})
}

// handler is everything the phone can reach. Nothing without the token from the code.
func (p *phoneLink) handler() http.Handler {
	mux := http.NewServeMux()
	base := "/p/" + p.token + "/"
	mux.HandleFunc(base, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != base {
			http.NotFound(w, r)
			return
		}
		b, _ := webFiles.ReadFile("web/phone.html")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		_, _ = w.Write(b)
	})
	on := func(name string, h http.HandlerFunc) {
		mux.HandleFunc(base+name, func(w http.ResponseWriter, r *http.Request) {
			p.mu.Lock()
			p.seen = time.Now()
			p.mu.Unlock()
			h(w, r)
		})
	}
	on("poll", func(w http.ResponseWriter, r *http.Request) { p.poll(&p.toDev, w, r) })
	on("time", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, map[string]any{"ms": nowMS()}) })
	on("say", func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil || !json.Valid(b) {
			fail(w, 400, "bad message")
			return
		}
		p.toPC.put(b)
		writeJSON(w, map[string]any{"ok": true})
	})
	on("chunk", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		seq, _ := strconv.Atoi(q.Get("seq"))
		p.mu.Lock()
		defer p.mu.Unlock()
		t := p.take
		if t == nil || t.id != q.Get("id") || t.closed {
			fail(w, 410, "that recording is over")
			return
		}
		if seq < t.next { // the answer got lost and the phone sent it again
			writeJSON(w, map[string]any{"next": t.next})
			return
		}
		if seq > t.next {
			fail(w, 409, strconv.Itoa(t.next))
			return
		}
		b, err := io.ReadAll(io.LimitReader(r.Body, 256<<20)) // all of it before any of it is written
		if err != nil {
			fail(w, 400, "the piece didn't arrive whole")
			return
		}
		if t.f == nil {
			ext := "webm"
			if strings.Contains(q.Get("type"), "mp4") {
				ext = "mp4"
			}
			t.path = filepath.Join(t.dir, "Phone."+ext)
			if t.f, err = os.OpenFile(t.path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644); err != nil {
				fail(w, 500, err.Error())
				return
			}
		}
		if _, err := t.f.Write(b); err != nil {
			fail(w, 507, "the PC couldn't save it: "+err.Error())
			return
		}
		t.bytes += int64(len(b))
		t.next++
		t.last = time.Now()
		writeJSON(w, map[string]any{"next": t.next})
	})
	on("done", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			ID      string
			Seconds float64
		}
		_ = json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&q)
		p.mu.Lock()
		if p.take != nil && p.take.id == q.ID {
			p.closeTake(q.Seconds)
		}
		p.mu.Unlock()
		writeJSON(w, map[string]any{"ok": true})
	})
	return mux
}

// closeTake finishes the phone's file (p.mu is held).
func (p *phoneLink) closeTake(seconds float64) {
	t := p.take
	if t == nil || t.closed {
		return
	}
	t.closed = true
	if t.f != nil {
		t.f.Close()
		if seconds > 0 {
			if err := fixMP4Duration(t.path, seconds); err != nil {
				log.Printf("phone video: length fix skipped: %v", err)
			}
		}
	}
	if t.hasScreen && t.f != nil && t.phoneAt > 0 && t.screenAt > 0 {
		d := (t.screenAt - t.phoneAt) / 1000
		first, second := filepath.Base(t.path), "Screen.mp4"
		if d < 0 {
			first, second, d = second, first, -d
		}
		_ = os.WriteFile(filepath.Join(t.dir, "How to line them up.txt"), []byte(fmt.Sprintf(
			"%s starts about %.2f seconds before %s.\r\n\r\nIn a video editor, put both at the start and cut the first %.2f seconds off %s.\r\nTo get it exact, clap once at the start and line up the clap.\r\n",
			first, d, second, d, first)), 0o644)
	}
	log.Printf("phone video: %d pieces, %d bytes, %.1f s", t.next, t.bytes, seconds)
}

// screenFile puts the screen's video in the folder of the running take, as "Screen.mp4".
func (p *phoneLink) screenFile(f *recording) (*recording, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f.f.Close()
	os.Remove(f.path)
	if p.take == nil || p.take.closed {
		return nil, errors.New("Start the phone first.")
	}
	path := filepath.Join(p.take.dir, "Screen.mp4")
	nf, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, err
	}
	p.take.hasScreen = true
	return &recording{f: nf, path: path, name: "Screen.mp4", started: f.started}, nil
}

func (p *phoneLink) screenStarted(ago float64) {
	p.mu.Lock()
	if p.take != nil {
		p.take.screenAt = nowMS() - ago*1000
	}
	p.mu.Unlock()
}

var takeName = regexp.MustCompile(`^\d{4}-\d\d-\d\d \d{6}( \(\d+\))?$`)

type phoneFolder struct {
	Name   string `json:"name"`
	Bytes  int64  `json:"bytes"`
	Phone  bool   `json:"phone"`
	Screen bool   `json:"screen"`
}

// phoneRoutes is what this PC's own window uses (127.0.0.1 only, with its own token).
func (a *App) phoneRoutes(api func(string, func(http.ResponseWriter, *http.Request))) {
	base := func() string { a.mu.Lock(); defer a.mu.Unlock(); return a.folder() }
	api("phone/info", func(w http.ResponseWriter, r *http.Request) {
		p := a.phone
		var urls []string
		for _, ip := range lanIPs() {
			urls = append(urls, fmt.Sprintf("https://%s:%d/p/%s/", ip, p.port, p.token))
		}
		var list []phoneFolder
		dir := base()
		es, _ := os.ReadDir(dir)
		for i := len(es) - 1; i >= 0 && len(list) < 12; i-- {
			if !es[i].IsDir() || !takeName.MatchString(es[i].Name()) {
				continue
			}
			f := phoneFolder{Name: es[i].Name()}
			in, _ := os.ReadDir(filepath.Join(dir, f.Name))
			for _, x := range in {
				if fi, err := x.Info(); err == nil {
					f.Bytes += fi.Size()
				}
				f.Phone = f.Phone || strings.HasPrefix(x.Name(), "Phone.")
				f.Screen = f.Screen || x.Name() == "Screen.mp4"
			}
			list = append(list, f)
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		res := map[string]any{"urls": urls, "error": p.err, "here": time.Since(p.seen) < 20*time.Second, "folders": list, "folder": dir}
		if t := p.take; t != nil {
			res["take"] = map[string]any{"id": t.id, "bytes": t.bytes, "closed": t.closed, "quiet": time.Since(t.last).Seconds(), "dir": filepath.Base(t.dir)}
		}
		writeJSON(w, res)
	})
	api("phone/poll", func(w http.ResponseWriter, r *http.Request) { a.phone.poll(&a.phone.toPC, w, r) })
	api("phone/say", func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil || !json.Valid(b) {
			fail(w, 400, "bad message")
			return
		}
		a.phone.toDev.put(b)
		writeJSON(w, map[string]any{"ok": true})
	})
	// A new take: its own folder, and the phone may start sending.
	api("phone/take", func(w http.ResponseWriter, r *http.Request) {
		p, now := a.phone, time.Now()
		dir := ""
		for n := 1; n < 50; n++ {
			name := now.Format("2006-01-02 150405")
			if n > 1 {
				name += fmt.Sprintf(" (%d)", n)
			}
			d := filepath.Join(base(), name)
			if err := os.MkdirAll(filepath.Dir(d), 0o755); err != nil {
				fail(w, 500, "Couldn't make the folder: "+err.Error())
				return
			}
			if err := os.Mkdir(d, 0o755); err == nil {
				dir = d
				break
			} else if !errors.Is(err, os.ErrExist) {
				fail(w, 500, "Couldn't make the folder: "+err.Error())
				return
			}
		}
		if dir == "" {
			fail(w, 500, "Couldn't find a free folder name.")
			return
		}
		p.mu.Lock()
		p.closeTake(0)
		p.take = &phoneTake{id: newToken()[:12], dir: dir, last: now}
		id := p.take.id
		p.mu.Unlock()
		writeJSON(w, map[string]any{"id": id, "dir": filepath.Base(dir)})
	})
	api("phone/times", func(w http.ResponseWriter, r *http.Request) {
		var q struct{ PhoneAt float64 }
		_ = json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&q)
		a.phone.mu.Lock()
		if t := a.phone.take; t != nil {
			t.phoneAt = q.PhoneAt
		}
		a.phone.mu.Unlock()
		writeJSON(w, map[string]any{"ok": true})
	})
	// Give up on the phone (it went away): keep what arrived. An empty folder is removed.
	api("phone/close", func(w http.ResponseWriter, r *http.Request) {
		a.phone.mu.Lock()
		a.phone.closeTake(0)
		if t := a.phone.take; t != nil {
			os.Remove(t.dir) // only works when it's empty
		}
		a.phone.mu.Unlock()
		writeJSON(w, map[string]any{"ok": true})
	})
	api("phone/open", func(w http.ResponseWriter, r *http.Request) {
		var q struct{ Name string }
		_ = json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&q)
		d := base()
		if q.Name != "" {
			if !takeName.MatchString(q.Name) {
				fail(w, 400, "not a recording")
				return
			}
			d = filepath.Join(d, q.Name)
		} else {
			_ = os.MkdirAll(d, 0o755)
		}
		if err := a.plat.Open(d); err != nil {
			fail(w, 500, err.Error())
			return
		}
		writeJSON(w, map[string]any{"ok": true})
	})
}
