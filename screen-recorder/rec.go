package main

// The recording itself, shared by Windows and the Linux test build. What differs (taking
// pictures, sound devices, the video encoder) is behind `backend`.
//
// The owner thread takes a picture each frame tick and converts it on all cores; an encoder
// goroutine writes it; a mixer goroutine writes the sound. A recording is one file, or
// several parts when something was cut or the last seconds are being kept. The parts are
// joined at the end without re-encoding (mp4join.go).

import (
	"errors"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

type rect struct{ left, top, right, bottom int32 }

type capturer interface {
	grab() (frameSrc, error) // the rows stay valid until the next grab or close
	close()
	kind() string
}

var (
	errWindowGone = errors.New("the window you were recording was closed")
	errDDALost    = errors.New("desktop duplication stopped")
)

type mediaWriter interface {
	video(nv12 []byte, t, d int64) error // times in 100 ns
	audio(pcm []byte, t, d int64) error
	finish() error
}

type soundDev struct {
	in    *audioIn
	close func()
	note  func() string
}

type pointerState struct {
	x, y   int32
	click  bool // the left button went down since the last call
	typing bool // keys were pressed (which ones is never looked at)
}

type backend interface {
	threadInit()
	openCapture(id string) (capturer, string, error)
	fallback(id string) (capturer, error) // when the fast way was taken away
	openSound(mic bool, id string) (*soundDev, string)
	// openWriter: w = 0 means sound only. first is written as the first picture when given.
	openWriter(path string, w, h, fps, bitrate int, audio bool, first []byte) (mediaWriter, string, error)
	pointer() pointerState
	privateRects(apps []string, area rect) []rect
}

type recPart struct {
	path    string
	w       mediaWriter
	base    int64   // first frame
	frames  []int64 // the frame of each picture written
	silent  bool    // no sound track
	vDone   bool
	aDone   bool
	done    chan struct{} // closed when the file is finished
	err     error
	started bool
}

func (p *recPart) baseSample(fps int) int64 { return p.base * mixRate / int64(fps) }

type frameJob struct {
	buf  []byte
	idx  int64
	part *recPart
}

type switchReq struct {
	id    string
	reply chan error
}

type cut struct {
	from int64 // frame
	to   int64 // -1 = until the next part starts
	mark int64 // the take mark it used up, to put back
}

type rec struct {
	marks    []int64 // chapter marks, as frames (pmu)
	gone     []span  // what was cut out of the finished video
	be       backend
	opts     NativeOpts
	clock    *pauseClock
	gate     *voiceGate
	cap      capturer
	conv     *nv12Conv
	zoom     *zoomer
	ow, oh   int
	bitrate  int
	audio    bool
	sys, mic *soundDev
	sides    []*recPart // separate microphone and computer sound
	pool     chan []byte
	jobs     chan frameJob
	encDone  chan struct{}
	stopVid  chan struct{}
	vidDone  chan struct{}
	stopAud  chan struct{}
	audDone  chan struct{}
	switchCh chan switchReq
	owner    chan func()

	pmu     sync.Mutex
	parts   []*recPart
	ready   *recPart // opened and waiting to take over at the next picture
	opening bool
	partNo  int
	cuts    []cut
	shown   int64 // the last frame number written

	frames, dropped, busy           atomic.Int64
	frozen                          atomic.Bool // the window is minimized, so its picture stands still
	grabNs, convNs, writeNs, writes atomic.Int64
	capName, source                 atomic.Value
	errMu                           sync.Mutex
	err                             error
	stopped                         atomic.Bool
	encoder, sysNote, micNote       string
	stopOnce                        sync.Once
	stopErr                         error
	seconds                         float64
}

func (r *rec) setErr(e error) {
	r.errMu.Lock()
	if r.err == nil {
		r.err = e
		log.Printf("recording error: %v", e)
	}
	r.errMu.Unlock()
}

func (r *rec) getErr() error {
	r.errMu.Lock()
	defer r.errMu.Unlock()
	return r.err
}

func startRec(be backend, o NativeOpts) (NativeRec, error) {
	r := &rec{be: be, opts: o, owner: make(chan func()), switchCh: make(chan switchReq)}
	ready := make(chan error)
	go func() {
		be.threadInit()
		ready <- r.open()
		for f := range r.owner {
			f()
		}
	}()
	if err := <-ready; err != nil {
		close(r.owner)
		return nil, err
	}
	return r, nil
}

func (r *rec) open() error {
	o := r.opts
	c, id, err := r.be.openCapture(o.Source)
	if err != nil {
		return err
	}
	r.cap = c
	r.capName.Store(c.kind())
	r.source.Store(id)
	first, err := c.grab()
	if err != nil {
		c.close()
		return err
	}
	r.ow, r.oh = outSize(first.w, first.h, o.MaxH)
	r.conv = newNV12Conv(r.ow, r.oh)
	r.zoom = &zoomer{max: o.Zoom, z: 1}
	const spare = 5
	r.pool = make(chan []byte, spare)
	for i := 0; i < spare; i++ {
		r.pool <- make([]byte, nv12Size(r.ow, r.oh))
	}
	buf0 := <-r.pool
	r.paint(first, buf0, 0)
	r.bitrate = o.Bitrate
	if r.bitrate <= 0 {
		r.bitrate = bitrateFor(r.ow, r.oh, o.FPS, o.Quality)
	}

	// Sound first, so the file knows whether it has a sound track.
	if o.System {
		r.sys, r.sysNote = r.be.openSound(false, "")
	}
	if o.Mic {
		if r.mic, r.micNote = r.be.openSound(true, o.MicID); r.mic != nil {
			r.mic.in.SetGain(o.MicBoostDB)
		}
	}
	r.audio = r.sys != nil || r.mic != nil
	closeAll := func() {
		r.closeSound()
		c.close()
	}

	w, enc, err := r.be.openWriter(o.Path, r.ow, r.oh, o.FPS, r.bitrate, r.audio, buf0)
	r.pool <- buf0
	if err != nil {
		closeAll()
		return err
	}
	r.encoder = enc
	r.parts = []*recPart{{path: o.Path, w: w, frames: []int64{0}, silent: !r.audio, done: make(chan struct{}), started: true}}
	r.frames.Store(1)
	if o.Tracks && r.sys != nil && r.mic != nil {
		for _, name := range []string{"mic", "computer"} {
			p := &recPart{path: r.tempName(name + ".m4a"), done: make(chan struct{})}
			if p.w, _, err = r.be.openWriter(p.path, 0, 0, o.FPS, 0, true, nil); err != nil {
				log.Printf("separate %s track not possible: %v", name, err)
				for _, s := range r.sides {
					s.w.finish()
					os.Remove(s.path)
				}
				r.sides, r.micNote = nil, "separate tracks weren't possible, so there is one"
				break
			}
			r.sides = append(r.sides, p)
		}
	}
	log.Printf("recording %s (%s capture, %dx%d source) at %dx%d, %d fps, %d bit/s, %s, %d cores, sound: system=%v mic=%v (boost %.0f dB), voice only=%v fast=%d zoom=%.1f tracks=%d replay=%d → %s",
		id, c.kind(), first.w, first.h, r.ow, r.oh, o.FPS, r.bitrate, r.encoder, r.conv.workers,
		r.sys != nil, r.mic != nil, o.MicBoostDB, o.VoiceOnly, o.VoiceFast, o.Zoom, len(r.sides), o.Replay, o.Path)

	r.clock = newPauseClock()
	var srcs []*audioIn
	var micIn, takes *audioIn
	if r.sys != nil {
		srcs = append(srcs, r.sys.in)
	}
	if r.mic != nil {
		srcs = append(srcs, r.mic.in)
		takes = r.mic.in
		if o.VoiceOnly {
			micIn = r.mic.in
		}
	}
	if o.VoiceOnly && micIn == nil {
		if r.micNote == "" {
			r.micNote = "no microphone"
		}
		r.micNote += ", so everything is recorded"
	}
	r.gate = newVoiceGate(r.clock, srcs, micIn, takes, time.Duration(o.VoiceHold*float64(time.Second)))
	if r.audio {
		r.stopAud, r.audDone = make(chan struct{}), make(chan struct{})
		go r.mixLoop()
	}
	r.jobs, r.encDone = make(chan frameJob, spare), make(chan struct{})
	go r.encodeLoop()
	r.stopVid, r.vidDone = make(chan struct{}), make(chan struct{})
	go func() { r.owner <- r.videoLoop }()
	return nil
}

func (r *rec) tempName(what string) string {
	dir := r.opts.TempDir
	if dir == "" {
		dir = filepath.Dir(r.opts.Path)
	}
	base := filepath.Base(r.opts.Path)
	return filepath.Join(dir, base[:len(base)-len(filepath.Ext(base))]+" "+what)
}

// paint turns a captured picture into a video frame: private windows covered, zoomed, webcam
// on top. It returns a cheap copy of the state before the webcam, for "did it change".
func (r *rec) paint(f frameSrc, buf []byte, dt float64) {
	if len(r.opts.Private) > 0 {
		area := rect{f.ox, f.oy, f.ox + int32(f.w), f.oy + int32(f.h)}
		f = coverRects(f, r.be.privateRects(r.opts.Private, area))
	}
	if r.zoom.max > 1 {
		p := r.be.pointer()
		r.zoom.step(f, p, dt)
	}
	r.conv.convertView(f, r.zoom.view(f), buf)
}

func (r *rec) addCam(buf []byte) {
	if r.opts.Cam != nil {
		r.opts.Cam.draw(buf, r.ow, r.oh)
	}
}

// ---------- parts ----------

// nextPart opens another file in the background; the next picture after that goes there.
func (r *rec) nextPart() {
	r.pmu.Lock()
	defer r.pmu.Unlock()
	if r.opening || r.ready != nil || r.stopped.Load() {
		return
	}
	r.opening = true
	r.partNo++
	path := r.tempName(fmt.Sprintf("part %d.mp4", r.partNo+1))
	go func() {
		r.be.threadInit()
		w, _, err := r.be.openWriter(path, r.ow, r.oh, r.opts.FPS, r.bitrate, r.audio, nil)
		r.pmu.Lock()
		defer r.pmu.Unlock()
		r.opening = false
		if err != nil {
			log.Printf("another part didn't open: %v", err)
			for i := range r.cuts { // can't cut: keep everything
				if r.cuts[i].to < 0 {
					r.cuts = r.cuts[:i]
					break
				}
			}
			return
		}
		r.ready = &recPart{path: path, w: w, silent: !r.audio, done: make(chan struct{})}
	}()
}

// emit hands a finished picture to the encoder, moving to the next part if one is ready.
func (r *rec) emit(buf []byte, idx int64) {
	r.pmu.Lock()
	if p := r.ready; p != nil {
		r.ready = nil
		p.base, p.started = idx, true
		r.parts = append(r.parts, p)
		for i := range r.cuts {
			if r.cuts[i].to < 0 {
				r.cuts[i].to = idx
			}
		}
	}
	p := r.parts[len(r.parts)-1]
	r.shown = idx
	r.pmu.Unlock()
	r.jobs <- frameJob{buf, idx, p}
	r.frames.Add(1)
}

// partDone finishes a file once both its picture and its sound are complete.
func (r *rec) partDone(p *recPart, video bool) {
	r.pmu.Lock()
	if video {
		p.vDone = true
	} else {
		p.aDone = true
	}
	fin := p.vDone && (p.aDone || p.silent) && p.w != nil
	w := p.w
	if fin {
		p.w = nil
	}
	r.pmu.Unlock()
	if fin {
		p.err = w.finish()
		close(p.done)
	}
}

func (r *rec) encodeLoop() {
	defer close(r.encDone)
	r.be.threadInit()
	dur := int64(10_000_000 / r.opts.FPS)
	var held *frameJob // written once the next one shows how long it lasts
	put := func(j *frameJob, until int64) {
		t := time.Now()
		r.pmu.Lock()
		w := j.part.w
		r.pmu.Unlock()
		err := w.video(j.buf, (j.idx-j.part.base)*dur, (until-j.idx)*dur)
		r.writeNs.Add(int64(time.Since(t)))
		r.writes.Add(1)
		r.pool <- j.buf
		if err != nil {
			r.setErr(err)
			return
		}
		r.pmu.Lock()
		j.part.frames = append(j.part.frames, j.idx)
		r.pmu.Unlock()
	}
	for j := range r.jobs {
		j := j
		if held != nil {
			put(held, j.idx)
			if held.part != j.part {
				r.partDone(held.part, true)
			}
		}
		held = &j
	}
	if held != nil {
		put(held, held.idx+1)
	}
	r.pmu.Lock()
	p := r.parts[len(r.parts)-1]
	r.pmu.Unlock()
	r.partDone(p, true)
}

// grab takes a picture, moving to the slower way if the fast one was taken away.
func (r *rec) grab() (frameSrc, error) {
	f, err := r.cap.grab()
	if z, ok := r.cap.(interface{ frozen() bool }); ok {
		if z.frozen() != r.frozen.Swap(z.frozen()) {
			log.Printf("the recorded window is minimized: %v", z.frozen())
		}
	} else {
		r.frozen.Store(false)
	}
	if err != errDDALost {
		return f, err
	}
	log.Printf("switching to the slower capture")
	c, err := r.be.fallback(r.source.Load().(string))
	if err != nil {
		return f, fmt.Errorf("the screen capture stopped: %v", err)
	}
	r.cap.close()
	r.cap = c
	r.capName.Store(c.kind())
	return c.grab()
}

func (r *rec) videoLoop() {
	defer close(r.vidDone)
	defer close(r.jobs)
	fps := int64(r.opts.FPS)
	last, opens := int64(0), int64(0)
	upTo := int64(0) // the clock's frame when the last picture was taken
	var fast *fastStep
	if r.opts.VoiceFast > 0 {
		fast = newFastStep(r.opts.VoiceFast, r.opts.FPS)
	}
	tick := time.NewTicker(time.Second / time.Duration(fps) / 2)
	defer tick.Stop()
	nextLog := time.Now().Add(10 * time.Second)
	nextKeep := time.Now().Add(replayPart)
	before := time.Now()
	var logged [3]int64
	for {
		select {
		case <-r.stopVid:
			return
		case req := <-r.switchCh:
			req.reply <- r.doSwitch(req.id)
			continue
		case <-tick.C:
		}
		if time.Now().After(nextLog) {
			r.logPerf(&logged)
			nextLog = time.Now().Add(10 * time.Second)
		}
		if r.opts.Replay > 0 && time.Now().After(nextKeep) {
			nextKeep = time.Now().Add(replayPart)
			r.nextPart()
			r.dropOldParts()
		}
		if !r.audio { // otherwise the mixer does this
			r.gate.tick()
		}
		if r.getErr() != nil {
			continue
		}
		quick := fast != nil && r.gate.fastOK()
		if quick {
			if !fast.due(time.Now()) {
				continue
			}
		} else if r.clock.Paused() {
			continue
		}
		idx := int64(r.clock.Active().Seconds() * float64(fps))
		if quick {
			idx = last + 1
		} else if idx <= last {
			continue
		}
		// When a voice starts it, the clock jumps ahead by the lead-in. The first new picture
		// fills that time, so picture and sound stay together.
		_, _, _, nowOpens := r.gate.state()
		jumped := !quick && nowOpens != opens
		var buf []byte
		select {
		case buf = <-r.pool:
		default: // the encoder hasn't caught up: the picture before stays a little longer
			if !jumped && !quick {
				r.busy.Add(1)
			}
			continue
		}
		t0 := time.Now()
		f, err := r.grab()
		if err != nil {
			r.pool <- buf
			r.setErr(err)
			continue
		}
		t1 := time.Now()
		r.paint(f, buf, math.Min(0.25, t1.Sub(before).Seconds()))
		before = t1
		if quick {
			frame := time.Second / time.Duration(fps)
			if !fast.changed(buf, r.ow, r.oh) || !r.gate.addFast(time.Duration(idx)*frame+frame/2) {
				r.pool <- buf
				continue
			}
		}
		r.addCam(buf)
		r.grabNs.Add(int64(t1.Sub(t0)))
		r.convNs.Add(int64(time.Since(t1)))
		if jumped {
			opens = nowOpens
			upTo = idx // the lead-in it fills isn't time we were too slow for
			idx = last + 1
		} else {
			r.dropped.Add(max(0, idx-max(last, upTo)-1))
		}
		r.emit(buf, idx)
		last = idx
	}
}

// logPerf writes where the time goes, every 10 seconds, so a slow PC can be diagnosed.
func (r *rec) logPerf(l *[3]int64) {
	now := [3]int64{r.frames.Load(), r.dropped.Load(), r.busy.Load()}
	n, w := max(1, now[0]-l[0]), max(1, r.writes.Swap(0))
	log.Printf("perf: %d frames in 10 s, skipped %d (encoder busy %d times); per frame: capture %.1f ms, convert %.1f ms, encode %.1f ms (%s capture)",
		now[0]-l[0], now[1]-l[1], now[2]-l[2], float64(r.grabNs.Swap(0))/float64(n)/1e6,
		float64(r.convNs.Swap(0))/float64(n)/1e6, float64(r.writeNs.Swap(0))/float64(w)/1e6, r.capName.Load())
	*l = now
}

// doSwitch changes what is recorded, on the owner thread. The video keeps its size; the new
// picture is fitted in with black bars if its shape differs.
func (r *rec) doSwitch(id string) error {
	c, newID, err := r.be.openCapture(id)
	if err != nil {
		return err
	}
	if _, err := c.grab(); err != nil {
		c.close()
		return err
	}
	r.cap.close()
	r.cap = c
	r.zoom.reset()
	r.capName.Store(c.kind())
	r.source.Store(newID)
	log.Printf("now recording %s (%s capture)", newID, c.kind())
	return nil
}

func (r *rec) Switch(id string) error {
	reply := make(chan error, 1)
	select {
	case r.switchCh <- switchReq{id, reply}:
	case <-r.vidDone:
		return errors.New("not recording")
	case <-time.After(5 * time.Second):
		return errors.New("the recorder is busy, try again")
	}
	select {
	case err := <-reply:
		return err
	case <-time.After(10 * time.Second):
		return errors.New("switching took too long")
	}
}

// mixLoop mixes the sound sources every 20 ms, 100 ms behind the clock so late packets
// still arrive in time.
func (r *rec) mixLoop() {
	defer close(r.audDone)
	r.be.threadInit()
	fps := r.opts.FPS
	var written int64
	at := 0 // which part the sound is in
	var clean *denoiser
	if r.opts.Denoise && r.mic != nil {
		clean = newDenoiser()
	}
	var sysB, micB []float32
	put := func(w mediaWriter, base int64, n int, src ...[]float32) error {
		pcm := mixTo16(src, n)
		t := (written - base) * 10_000_000 / mixRate
		return w.audio(pcm, t, (written-base+int64(n))*10_000_000/mixRate-t)
	}
	flush := func(target int64) error {
		for target > written {
			n := target - written
			if n > mixRate/5 {
				n = mixRate / 5
			}
			r.pmu.Lock()
			for at+1 < len(r.parts) && r.parts[at+1].baseSample(fps) <= written {
				p := r.parts[at]
				at++
				r.pmu.Unlock()
				r.partDone(p, false)
				r.pmu.Lock()
			}
			p := r.parts[at]
			if at+1 < len(r.parts) {
				n = min(n, r.parts[at+1].baseSample(fps)-written)
			}
			w := p.w
			r.pmu.Unlock()
			var src [][]float32
			if r.sys != nil {
				sysB = append(sysB[:0], make([]float32, n*2)...)
				r.sys.in.Take(sysB, int(n))
				src = append(src, sysB)
			}
			if r.mic != nil {
				micB = append(micB[:0], make([]float32, n*2)...)
				r.mic.in.Take(micB, int(n))
				if clean != nil {
					clean.process(micB)
				}
				src = append(src, micB)
			}
			if err := put(w, p.baseSample(fps), int(n), src...); err != nil {
				return err
			}
			if len(r.sides) == 2 {
				for i, b := range [][]float32{micB, sysB} {
					if err := put(r.sides[i].w, 0, int(n), b); err != nil {
						return err
					}
				}
			}
			written += n
		}
		return nil
	}
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-r.stopAud:
			r.pmu.Lock()
			end := (r.shown + 1) * mixRate / int64(fps)
			r.pmu.Unlock()
			if err := flush(end); err != nil {
				r.setErr(err)
			}
			for {
				r.pmu.Lock()
				if at >= len(r.parts) {
					r.pmu.Unlock()
					return
				}
				p := r.parts[at]
				at++
				r.pmu.Unlock()
				r.partDone(p, false)
			}
		case <-tick.C:
		}
		r.gate.tick()
		if r.getErr() == nil {
			// Never past the newest picture: a part may still begin there.
			r.pmu.Lock()
			lim := r.shown * mixRate / int64(fps)
			r.pmu.Unlock()
			target := int64((r.clock.Active().Seconds() - 0.1) * mixRate)
			if err := flush(min(target, lim)); err != nil {
				r.setErr(err)
			}
		}
	}
}

func (r *rec) closeSound() {
	for _, d := range []*soundDev{r.sys, r.mic} {
		if d != nil {
			d.close()
		}
	}
}

func (r *rec) Pause(p bool)  { r.gate.setManual(p) }
func (r *rec) Force(on bool) { r.gate.setForce(on) }

// ---------- "I messed up" ----------

// MessUp throws away the last take: everything since the last time talking started after a
// break. It returns how many seconds go. Nothing is deleted until the recording is saved,
// so PutBack can undo it.
func (r *rec) MessUp() (float64, error) {
	if r.stopped.Load() || r.opts.Replay > 0 {
		return 0, errors.New("not recording")
	}
	fps := int64(r.opts.FPS)
	r.pmu.Lock()
	now := r.shown + 1
	open := false
	for _, c := range r.cuts {
		open = open || c.to < 0
	}
	if open {
		r.pmu.Unlock()
		return 0, errors.New("still cutting the last one, try again in a second")
	}
	cuts := append([]cut(nil), r.cuts...)
	r.pmu.Unlock()
	mark := r.gate.lastTake(float64(now) / float64(fps))
	from := max(0, int64(mark*float64(fps)))
	gone := now - from - cutIn(cuts, from, now)
	if gone < fps/3 {
		r.gate.addTake(mark)

		return 0, errors.New("there's nothing before this to throw away")
	}
	r.pmu.Lock()
	r.cuts = append(r.cuts, cut{from: from, to: -1, mark: from})
	r.pmu.Unlock()
	r.nextPart()
	log.Printf("messed up: frames %d to %d go", from, now)
	return float64(gone) / float64(fps), nil
}

// Mark remembers this moment as a chapter.
func (r *rec) Mark() (float64, error) {
	if r.stopped.Load() || r.opts.Replay > 0 {
		return 0, errors.New("not recording")
	}
	r.pmu.Lock()
	defer r.pmu.Unlock()
	at := r.shown + 1
	if n := len(r.marks); n > 0 && at-r.marks[n-1] < int64(r.opts.FPS) {
		return float64(n), nil // a double press
	}
	r.marks = append(r.marks, at)
	return float64(len(r.marks)), nil
}

func (r *rec) Marks() []float64 {
	r.pmu.Lock()
	defer r.pmu.Unlock()
	return marksAfter(r.marks, r.gone, r.opts.FPS)
}

// marksAfter moves marks to where they are once the cuts are out; marks inside a cut go too.
func marksAfter(marks []int64, cuts []span, fps int) []float64 {
	var out []float64
	for _, m := range marks {
		off, in := int64(0), false
		for _, c := range mergeSpans(cuts) {
			in = in || m >= c.from && m < c.to
			if c.to <= m {
				off += c.to - c.from
			}
		}
		if !in {
			out = append(out, float64(m-off)/float64(fps))
		}
	}
	return out
}

func mergeSpans(in []span) []span {
	s := append([]span(nil), in...)
	sort.Slice(s, func(i, j int) bool { return s[i].from < s[j].from })
	var out []span
	for _, c := range s {
		if n := len(out); n > 0 && c.from <= out[n-1].to {
			out[n-1].to = max(out[n-1].to, c.to)
		} else {
			out = append(out, c)
		}
	}
	return out
}

// PutBack undoes the last MessUp.
func (r *rec) PutBack() error {
	r.pmu.Lock()
	defer r.pmu.Unlock()
	if len(r.cuts) == 0 {
		return errors.New("nothing to put back")
	}
	c := r.cuts[len(r.cuts)-1]
	r.cuts = r.cuts[:len(r.cuts)-1]
	r.gate.addTake(float64(c.mark) / float64(r.opts.FPS))
	return nil
}

// cutIn counts the frames of [a, b) that are cut.
func cutIn(cuts []cut, a, b int64) int64 {
	var in []span
	for _, c := range cuts {
		to := c.to
		if to < 0 || to > b {
			to = b
		}
		if from := max(a, c.from); from < to {
			in = append(in, span{from, to})
		}
	}
	n := int64(0)
	for i, s := range in { // cuts can overlap: count each frame once
		part := []span{s}
		for _, o := range in[:i] {
			var next []span
			for _, p := range part {
				if o.to <= p.from || o.from >= p.to {
					next = append(next, p)
					continue
				}
				if o.from > p.from {
					next = append(next, span{p.from, o.from})
				}
				if o.to < p.to {
					next = append(next, span{o.to, p.to})
				}
			}
			part = next
		}
		for _, p := range part {
			n += p.to - p.from
		}
	}
	return n
}

// ---------- the last seconds ----------

const replayPart = 45 * time.Second

// dropOldParts deletes what is too old to be saved any more.
func (r *rec) dropOldParts() {
	r.pmu.Lock()
	defer r.pmu.Unlock()
	keep := r.shown - int64(r.opts.Replay+5)*int64(r.opts.FPS)
	for i := 0; i+1 < len(r.parts); i++ {
		// The mixer walks the list by position, so a dropped part stays as an empty entry.
		if p := r.parts[i]; p.path != "" && p.w == nil && r.parts[i+1].base <= keep {
			os.Remove(p.path)
			p.path, p.frames = "", nil
		}
	}
}

// SaveLast writes the last `Replay` seconds to out while recording goes on.
func (r *rec) SaveLast(out string) (float64, error) {
	if r.opts.Replay <= 0 {
		return 0, errors.New("the last seconds aren't being kept")
	}
	r.pmu.Lock()
	n := len(r.parts)
	r.pmu.Unlock()
	r.nextPart()
	for i := 0; ; i++ { // wait for the current part to be complete
		r.pmu.Lock()
		cur := r.parts[n-1]
		r.pmu.Unlock()
		select {
		case <-cur.done:
		case <-time.After(100 * time.Millisecond):
			if i < 80 {
				if i%10 == 9 {
					r.nextPart()
				}
				continue
			}
			return 0, errors.New("it took too long to save, try again")
		}
		break
	}
	fps := int64(r.opts.FPS)
	r.pmu.Lock()
	end := r.parts[n].base
	start := max(0, end-int64(r.opts.Replay)*fps)
	var list []joinPart
	for i, p := range r.parts[:n] {
		if p.path != "" && r.parts[i+1].base > start && p.err == nil {
			list = append(list, joinPart{p.path, p.base, append([]int64(nil), p.frames...)})
		}
	}
	r.pmu.Unlock()
	// Video can only start at a key picture: take the one just before.
	if len(list) > 0 {
		if ts, err := readMP4(list[0].path); err == nil {
			if v := pickTrack(ts, "vide"); v != nil && len(v.samples) == len(list[0].frames) {
				k := list[0].base
				for i, s := range v.samples {
					if s.key && list[0].frames[i] <= start {
						k = list[0].frames[i]
					}
				}
				start = k
			}
		}
	}
	return joinMP4(out, list, nil, r.opts.FPS, []span{{0, start}})
}

// ---------- the end ----------

func (r *rec) Stop() error {
	r.stopOnce.Do(func() {
		r.pmu.Lock()
		r.stopped.Store(true)
		r.pmu.Unlock()
		close(r.stopVid)
		<-r.vidDone // this also closes the job queue
		<-r.encDone
		if r.stopAud != nil {
			close(r.stopAud)
			<-r.audDone
		}
		r.closeSound()
		done := make(chan struct{})
		r.owner <- func() { r.cap.close(); close(done) }
		<-done
		close(r.owner)
		for _, s := range r.sides {
			s.err = s.w.finish()
		}
		for { // a part that opened too late to be used
			r.pmu.Lock()
			p, wait := r.ready, r.opening
			r.ready = nil
			r.pmu.Unlock()
			if p != nil {
				p.w.finish()
				os.Remove(p.path)
			}
			if !wait {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		err := r.getErr()
		if err == errWindowGone {
			err = nil
		}
		for _, p := range r.parts {
			<-p.done
			if p.err != nil && err == nil {
				err = p.err
			}
		}
		if r.opts.Replay > 0 {
			for _, p := range r.parts {
				os.Remove(p.path)
			}
		} else if e := r.finishFile(); e != nil && err == nil {
			err = e
		}
		r.stopErr = err
		log.Printf("recording finished: %d frames, %d skipped (encoder busy %d times), %d parts, %d cuts, %.2f s, err=%v",
			r.frames.Load(), r.dropped.Load(), r.busy.Load(), len(r.parts), len(r.cuts), r.seconds, err)
	})
	return r.stopErr
}

// finishFile leaves a simple recording as it is, and joins one with parts, cuts, extra
// tracks, or picture times that didn't come out right.
func (r *rec) finishFile() error {
	fps := int64(r.opts.FPS)
	p0 := r.parts[0]
	last := p0.frames[len(p0.frames)-1] + 1
	need := len(r.parts) > 1 || len(r.cuts) > 0 || len(r.sides) > 0
	if !need {
		ts, err := readMP4(p0.path)
		if err != nil {
			return err
		}
		v := pickTrack(ts, "vide")
		r.seconds = float64(last) / float64(fps)
		if v == nil || len(v.samples) != len(p0.frames) {
			log.Printf("picture count differs from what was written; leaving the file as it is")
			return nil
		}
		for i, s := range v.samples {
			if d := float64(s.dts-v.samples[0].dts)/float64(v.scale) - float64(p0.frames[i])/float64(fps); math.Abs(d) > 1.5/float64(fps) {
				log.Printf("picture %d is %.2f s off in the file; putting the times right", i, d)
				need = true
				break
			}
		}
		if !need {
			return nil
		}
	}
	var list []joinPart
	for _, p := range r.parts {
		if len(p.frames) > 0 {
			list = append(list, joinPart{p.path, p.base, p.frames})
		}
	}
	end := int64(0)
	for _, p := range list {
		end = max(end, p.frames[len(p.frames)-1]+1)
	}
	var cuts []span
	for i, c := range r.cuts {
		to := c.to
		// Under a second between "I messed up" and Stop is just the way to the button.
		if to < 0 || i == len(r.cuts)-1 && end-to < fps {
			to = 1 << 40
		}
		cuts = append(cuts, span{c.from, to})
	}
	r.gone = cuts
	var sides []joinSide
	for i, s := range r.sides {
		if s.err == nil {
			sides = append(sides, joinSide{path: s.path, name: []string{"Microphone", "Computer sound"}[i]})
		}
	}
	// Written beside the original first: the parts go only when the finished video exists.
	out := r.opts.Path + ".new"
	sec, err := joinMP4(out, list, sides, r.opts.FPS, cuts)
	if err != nil {
		os.Remove(out)
		if err == errNothingLeft {
			for _, p := range r.parts {
				os.Remove(p.path)
			}
			for _, s := range r.sides {
				os.Remove(s.path)
			}
			return err
		}
		return fmt.Errorf("the pieces couldn't be joined (%v); they're in %s", err, filepath.Dir(r.tempName("x")))
	}
	if err := os.Rename(out, r.opts.Path); err != nil {
		return err
	}
	r.seconds = sec
	for _, p := range r.parts[1:] {
		os.Remove(p.path)
	}
	for _, s := range r.sides {
		os.Remove(s.path)
	}
	return nil
}

func (r *rec) Status() NativeStatus {
	r.pmu.Lock()
	cuts := append([]cut(nil), r.cuts...)
	shown, marks := r.shown+1, len(r.marks)
	var bytes int64
	for _, p := range r.parts {
		if fi, err := os.Stat(p.path); err == nil {
			bytes += fi.Size()
		}
	}
	r.pmu.Unlock()
	st := NativeStatus{Running: !r.stopped.Load(), Frames: r.frames.Load(), Dropped: r.dropped.Load(),
		Size: fmt.Sprintf("%d×%d", r.ow, r.oh), Encoder: r.encoder, SysNote: r.sysNote, MicNote: r.micNote,
		Bitrate: r.bitrate, Bytes: bytes, Cuts: len(cuts), Marks: marks, Replay: r.opts.Replay}
	st.Capture, _ = r.capName.Load().(string)
	st.Source, _ = r.source.Load().(string)
	st.Seconds = r.clock.Active().Seconds() - float64(cutIn(cuts, 0, shown))/float64(r.opts.FPS)
	if st.Seconds < 0 {
		st.Seconds = 0
	}
	if r.stopped.Load() {
		st.Seconds = r.seconds
	}
	st.Waiting, st.Paused, st.Forced, _ = r.gate.state()
	st.Voice = r.gate.mic != nil
	st.Frozen = r.frozen.Load()
	if r.opts.VoiceFast > 0 && r.gate.fastOK() {
		st.Fast = r.opts.VoiceFast
	}
	if r.sys != nil {
		st.SysLevel, st.SysOK = r.sys.in.Level()
		if n := r.sys.note(); n != "" {
			st.SysNote = n
		}
	}
	if r.mic != nil {
		st.MicLevel, st.MicOK = r.mic.in.Level()
		if n := r.mic.note(); n != "" {
			st.MicNote = n
		}
	}
	if e := r.getErr(); e != nil {
		st.Err = e.Error()
	}
	return st
}
