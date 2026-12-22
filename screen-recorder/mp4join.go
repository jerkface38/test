package main

// Reading recorded MP4s and writing a finished one: joins parts, leaves out cuts, puts every
// picture at its true time and adds extra sound tracks. Nothing is re-encoded, so it's fast
// and loses no quality. Handles both what Windows writes (fragments with absolute offsets and
// no start times) and ordinary fragmented or plain MP4s, also ones cut short by a crash.

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"sort"
)

type mSample struct {
	off  int64
	size uint32
	dur  uint32
	cts  int32
	key  bool
	dts  int64
	desc int // which of the track's codec settings it uses
}

type mTrack struct {
	id      uint32
	kind    string // vide | soun
	scale   uint32
	entries [][]byte // the sample descriptions (codec settings); a joined file can have several
	w, h    uint32   // 16.16
	samples []mSample
	defDur  uint32
	defSize uint32
	defFlag uint32
	next    int64 // where the next fragment starts when the file doesn't say
}

func (t *mTrack) seconds() float64 {
	if len(t.samples) == 0 || t.scale == 0 {
		return 0
	}
	l := t.samples[len(t.samples)-1]
	return float64(l.dts+int64(l.dur)) / float64(t.scale)
}

func kidsOf(b []byte, x box) map[string][]box {
	m := map[string][]box{}
	ks, _ := readBoxes(b, x.start+x.hdr, x.end)
	for _, k := range ks {
		m[k.typ] = append(m[k.typ], k)
	}
	return m
}

func be32(b []byte, o int) uint32 { return binary.BigEndian.Uint32(b[o:]) }
func be64(b []byte, o int) uint64 { return binary.BigEndian.Uint64(b[o:]) }

func readMP4(path string) (tracks []*mTrack, err error) {
	defer func() {
		if e := recover(); e != nil { // a damaged box: report it, never crash
			err = fmt.Errorf("damaged file: %v", e)
		}
	}()
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	end := st.Size()
	hdr := make([]byte, 16)
	for pos := int64(0); pos+8 <= end; {
		if _, e := f.ReadAt(hdr[:8], pos); e != nil {
			break
		}
		size, h := int64(be32(hdr, 0)), int64(8)
		typ := string(hdr[4:8])
		if size == 1 {
			if _, e := f.ReadAt(hdr[8:16], pos+8); e != nil {
				break
			}
			size, h = int64(be64(hdr, 8)), 16
		}
		if size == 0 {
			size = end - pos
		}
		if size < h {
			break
		}
		if (typ == "moov" || typ == "moof") && pos+size <= end {
			b := make([]byte, size)
			if _, e := f.ReadAt(b, pos); e != nil {
				break
			}
			root := box{start: 0, end: int(size), hdr: int(h)}
			if typ == "moov" {
				tracks = readTracks(b, root)
			} else {
				readFragment(b, root, pos, tracks)
			}
		}
		pos += size
	}
	if len(tracks) == 0 {
		return nil, errors.New("no video in the file")
	}
	for _, t := range tracks { // drop what a crash left unwritten
		for n := len(t.samples); n > 0 && t.samples[n-1].off+int64(t.samples[n-1].size) > end; n-- {
			t.samples = t.samples[:n-1]
		}
	}
	return tracks, nil
}

func readTracks(b []byte, moov box) []*mTrack {
	var out []*mTrack
	m := kidsOf(b, moov)
	for _, tb := range m["trak"] {
		tk := kidsOf(b, tb)
		if len(tk["tkhd"]) == 0 || len(tk["mdia"]) == 0 {
			continue
		}
		t := &mTrack{}
		p := tk["tkhd"][0].start + 8
		if b[p] == 1 {
			t.id = be32(b, p+20)
		} else {
			t.id = be32(b, p+12)
		}
		e := tk["tkhd"][0].end
		t.w, t.h = be32(b, e-8), be32(b, e-4)
		md := kidsOf(b, tk["mdia"][0])
		q := md["mdhd"][0].start + 8
		if b[q] == 1 {
			t.scale = be32(b, q+20)
		} else {
			t.scale = be32(b, q+12)
		}
		t.kind = string(b[md["hdlr"][0].start+16 : md["hdlr"][0].start+20])
		stbl := kidsOf(b, kidsOf(b, md["minf"][0])["stbl"][0])
		sd := stbl["stsd"][0].start + 16
		for n := be32(b, sd-4); n > 0; n-- {
			l := int(be32(b, sd))
			t.entries = append(t.entries, append([]byte(nil), b[sd:sd+l]...))
			sd += l
		}
		readTable(b, stbl, t)
		out = append(out, t)
	}
	if len(m["mvex"]) > 0 {
		for _, x := range kidsOf(b, m["mvex"][0])["trex"] {
			for _, t := range out {
				if t.id == be32(b, x.start+12) {
					t.defDur, t.defSize, t.defFlag = be32(b, x.start+20), be32(b, x.start+24), be32(b, x.start+28)
				}
			}
		}
	}
	return out
}

// readTable reads the samples of a plain (not fragmented) MP4 track.
func readTable(b []byte, s map[string][]box, t *mTrack) {
	at := func(n string) int {
		if len(s[n]) == 0 {
			return -1
		}
		return s[n][0].start + 8
	}
	sz := at("stsz")
	if sz < 0 || be32(b, sz+8) == 0 {
		return
	}
	n := int(be32(b, sz+8))
	t.samples = make([]mSample, n)
	for i := range t.samples {
		if u := be32(b, sz+4); u != 0 {
			t.samples[i].size = u
		} else {
			t.samples[i].size = be32(b, sz+12+i*4)
		}
	}
	i, p := 0, at("stts")
	for k := 0; k < int(be32(b, p+4)); k++ {
		for c := be32(b, p+8+k*8); c > 0 && i < n; c-- {
			t.samples[i].dur, t.samples[i].dts = be32(b, p+12+k*8), t.next
			t.next += int64(t.samples[i].dur)
			i++
		}
	}
	if p = at("ctts"); p >= 0 {
		i = 0
		for k := 0; k < int(be32(b, p+4)); k++ {
			for c := be32(b, p+8+k*8); c > 0 && i < n; c-- {
				t.samples[i].cts = int32(be32(b, p+12+k*8))
				i++
			}
		}
	}
	if p = at("stss"); p >= 0 {
		for k := 0; k < int(be32(b, p+4)); k++ {
			t.samples[be32(b, p+8+k*4)-1].key = true
		}
	} else {
		for i := range t.samples {
			t.samples[i].key = true
		}
	}
	var chunks []int64
	if p = at("stco"); p >= 0 {
		for k := 0; k < int(be32(b, p+4)); k++ {
			chunks = append(chunks, int64(be32(b, p+8+k*4)))
		}
	} else if p = at("co64"); p >= 0 {
		for k := 0; k < int(be32(b, p+4)); k++ {
			chunks = append(chunks, int64(be64(b, p+8+k*8)))
		}
	}
	p = at("stsc")
	runs := int(be32(b, p+4))
	i = 0
	for k, r := 0, 0; k < len(chunks); k++ {
		for r+1 < runs && int(be32(b, p+8+(r+1)*12)) <= k+1 {
			r++
		}
		off := chunks[k]
		for c := be32(b, p+12+r*12); c > 0 && i < n; c-- {
			t.samples[i].off = off
			t.samples[i].desc = max(0, min(int(be32(b, p+16+r*12))-1, len(t.entries)-1))
			off += int64(t.samples[i].size)
			i++
		}
	}
}

func readFragment(b []byte, moof box, pos int64, tracks []*mTrack) {
	after := pos // where the previous track's data ended (old-style files rely on it)
	for n, tf := range kidsOf(b, moof)["traf"] {
		k := kidsOf(b, tf)
		p := k["tfhd"][0].start + 8
		fl := be32(b, p) & 0xFFFFFF
		var t *mTrack
		for _, x := range tracks {
			if x.id == be32(b, p+4) {
				t = x
			}
		}
		if t == nil {
			continue
		}
		dur, size, flag := t.defDur, t.defSize, t.defFlag
		base := pos
		if n > 0 && fl&0x20000 == 0 {
			base = after
		}
		p += 8
		if fl&1 != 0 {
			base = int64(be64(b, p))
			p += 8
		}
		if fl&2 != 0 {
			p += 4
		}
		if fl&8 != 0 {
			dur = be32(b, p)
			p += 4
		}
		if fl&0x10 != 0 {
			size = be32(b, p)
			p += 4
		}
		if fl&0x20 != 0 {
			flag = be32(b, p)
		}
		if td := k["tfdt"]; len(td) > 0 {
			q := td[0].start + 8
			if b[q] == 1 {
				t.next = int64(be64(b, q+4))
			} else {
				t.next = int64(be32(b, q+4))
			}
		}
		off := base
		for _, tr := range k["trun"] {
			q := tr.start + 8
			tl := be32(b, q) & 0xFFFFFF
			cnt := int(be32(b, q+4))
			q += 8
			if tl&1 != 0 {
				off = base + int64(int32(be32(b, q)))
				q += 4
			}
			first, hasFirst := uint32(0), tl&4 != 0
			if hasFirst {
				first = be32(b, q)
				q += 4
			}
			for i := 0; i < cnt; i++ {
				s := mSample{off: off, size: size, dur: dur, dts: t.next}
				sf := flag
				if i == 0 && hasFirst {
					sf = first
				}
				if tl&0x100 != 0 {
					s.dur = be32(b, q)
					q += 4
				}
				if tl&0x200 != 0 {
					s.size = be32(b, q)
					q += 4
				}
				if tl&0x400 != 0 {
					sf = be32(b, q)
					q += 4
				}
				if tl&0x800 != 0 {
					s.cts = int32(be32(b, q))
					q += 4
				}
				s.key = sf&0x10000 == 0
				t.samples = append(t.samples, s)
				off += int64(s.size)
				t.next += int64(s.dur)
			}
		}
		after = off
	}
}

func pickTrack(ts []*mTrack, kind string) *mTrack {
	for _, t := range ts {
		if t.kind == kind && len(t.samples) > 0 {
			return t
		}
	}
	return nil
}

// pickSound finds the n-th sound track that has anything in it.
func pickSound(ts []*mTrack, n int) *mTrack {
	for _, t := range ts {
		if t.kind == "soun" && len(t.samples) > 0 {
			if n == 0 {
				return t
			}
			n--
		}
	}
	return nil
}

// mp4Seconds is a file's length from its own samples.
func mp4Seconds(path string) (float64, error) {
	ts, err := readMP4(path)
	if err != nil {
		return 0, err
	}
	best := 0.0
	for _, t := range ts {
		best = math.Max(best, t.seconds())
	}
	if best <= 0 {
		return 0, errors.New("nothing recorded in the file")
	}
	return best, nil
}

// ---------- joining ----------

// span is a piece of the recording's own timeline, in frames: [from, to).
type span struct{ from, to int64 }

type joinPart struct {
	path   string
	base   int64   // the frame its first picture belongs to
	frames []int64 // the frame each picture belongs to, when known
}

// joinSide is an extra sound track: the n-th one in a file that runs the whole time.
type joinSide struct {
	path, name string
	track      int
}

type joinRef struct {
	file int
	s    mSample
	at   int64 // video: output frame · sound: unused
	desc int
	t    float64 // sound: start on the recording's timeline, in seconds
}

func inCut(cuts []span, f int64) bool {
	for _, c := range cuts {
		if f >= c.from && f < c.to {
			return true
		}
	}
	return false
}

// joinMP4 writes out from the parts, without the cuts. sides run the whole time and become
// extra sound tracks. It returns the finished length in seconds.
func joinMP4(out string, parts []joinPart, sides []joinSide, fps int, cuts []span) (float64, error) {
	var files []string
	var video []joinRef
	var descs [][]byte
	var vw, vh uint32
	var keep []span
	type sound struct {
		name string
		desc []byte
		au   []joinRef
	}
	var sounds []sound
	main := sound{name: "Everything"}
	addSound := func(s *sound, t *mTrack, file int, base float64) {
		if s.desc == nil {
			s.desc = t.entries[0]
		}
		for _, x := range t.samples {
			s.au = append(s.au, joinRef{file: file, s: x, t: base + float64(x.dts)/float64(t.scale)})
		}
	}
	for _, p := range parts {
		ts, err := readMP4(p.path)
		if err != nil {
			return 0, err
		}
		file := len(files)
		files = append(files, p.path)
		v := pickTrack(ts, "vide")
		if v == nil {
			return 0, errors.New("a part has no pictures")
		}
		if vw == 0 {
			vw, vh = v.w, v.h
		}
		descOf := make([]int, len(v.entries))
		for e, entry := range v.entries {
			descOf[e] = -1
			for i, d := range descs {
				if string(d) == string(entry) {
					descOf[e] = i
				}
			}
			if descOf[e] < 0 {
				descOf[e] = len(descs)
				descs = append(descs, entry)
			}
		}
		frameOf := func(i int) int64 {
			if len(p.frames) == len(v.samples) {
				return p.frames[i]
			}
			s := v.samples[i]
			return p.base + int64(math.Round(float64(s.dts+int64(s.cts)-int64(v.samples[0].cts))/float64(v.scale)*float64(fps)))
		}
		waiting := true // a picture can only start at a key picture
		for i, s := range v.samples {
			f := frameOf(i)
			if inCut(cuts, f) {
				if !waiting {
					keep[len(keep)-1].to = f
				}
				waiting = true
				continue
			}
			if waiting && !s.key {
				continue
			}
			if waiting {
				waiting = false
				keep = append(keep, span{f, f + 1})
			}
			keep[len(keep)-1].to = f + 1
			video = append(video, joinRef{file: file, s: s, at: f, desc: descOf[s.desc]})
		}
		if a := pickTrack(ts, "soun"); a != nil {
			addSound(&main, a, file, float64(p.base)/float64(fps))
		}
	}
	if len(video) == 0 {
		return 0, errNothingLeft
	}
	// Parts that follow on directly are one piece; a cut begins exactly where it was asked.
	for i := range keep {
		if i+1 < len(keep) {
			to := keep[i+1].from
			for _, c := range cuts {
				if c.from >= keep[i].from && c.from < to {
					to = c.from
				}
			}
			if to > keep[i].to {
				keep[i].to = to
			}
		}
	}
	outAt := make([]int64, len(keep)+1)
	for i, k := range keep {
		outAt[i+1] = outAt[i] + k.to - k.from
	}
	k := 0
	for i := range video {
		for video[i].at >= keep[k].to {
			k++
		}
		video[i].at = outAt[k] + video[i].at - keep[k].from
	}
	total := outAt[len(keep)]
	seconds := float64(total) / float64(fps)

	if len(main.au) > 0 {
		sounds = append(sounds, main)
	}
	for _, side := range sides {
		ts, err := readMP4(side.path)
		if err != nil {
			continue // the main sound is still complete
		}
		if a := pickSound(ts, side.track); a != nil {
			s := sound{name: side.name}
			addSound(&s, a, len(files), 0)
			files = append(files, side.path)
			sounds = append(sounds, s)
		}
	}
	// Sound comes in blocks of 1024 samples. For each output block take the recorded block
	// nearest to that moment, so no cut can push sound and picture apart.
	n := int(math.Ceil(seconds * mixRate / 1024))
	for si := range sounds {
		all := sounds[si].au
		sort.SliceStable(all, func(i, j int) bool { return all[i].t < all[j].t })
		pick := make([]joinRef, 0, n)
		k := 0
		for i := 0; i < n; i++ {
			at := float64(i) * 1024 / mixRate * float64(fps) // in output frames
			for k+1 < len(keep) && at >= float64(outAt[k+1]) {
				k++
			}
			want := (float64(keep[k].from) + at - float64(outAt[k])) / float64(fps)
			j := sort.Search(len(all), func(j int) bool { return all[j].t >= want })
			if j == len(all) || j > 0 && want-all[j-1].t < all[j].t-want {
				j--
			}
			pick = append(pick, all[j])
		}
		sounds[si].au = pick
	}

	// ---------- write ----------
	in := make([]*os.File, len(files))
	for i, p := range files {
		f, err := os.Open(p)
		if err != nil {
			return 0, err
		}
		defer f.Close()
		in[i] = f
	}
	tmp := out + ".joining"
	of, err := os.Create(tmp)
	if err != nil {
		return 0, err
	}
	ok := false
	defer func() {
		if !ok {
			of.Close()
			os.Remove(tmp)
		}
	}()
	w := bufio.NewWriterSize(of, 1<<20)
	ftyp := mkBox("ftyp", []byte("isom\x00\x00\x02\x00isomiso2avc1mp41"))
	w.Write(ftyp)
	w.Write([]byte{0, 0, 0, 1, 'm', 'd', 'a', 't', 0, 0, 0, 0, 0, 0, 0, 0})
	pos := int64(len(ftyp) + 16)
	mdat := pos - 16
	var buf []byte
	copySample := func(r joinRef) error {
		if cap(buf) < int(r.s.size) {
			buf = make([]byte, r.s.size*2)
		}
		b := buf[:r.s.size]
		if _, err := in[r.file].ReadAt(b, r.s.off); err != nil {
			return err
		}
		_, err := w.Write(b)
		pos += int64(len(b))
		return err
	}
	vChunks := make([]chunk, 0)
	aChunks := make([][]chunk, len(sounds))
	aAt := make([]int, len(sounds))
	for vi := 0; vi < len(video); { // about half a second of each in turn
		c := chunk{off: pos, desc: video[vi].desc}
		until := video[vi].at + int64(fps)/2 + 1
		for vi < len(video) && video[vi].at < until && video[vi].desc == c.desc {
			if err := copySample(video[vi]); err != nil {
				return 0, err
			}
			c.n++
			vi++
		}
		vChunks = append(vChunks, c)
		for si := range sounds {
			c := chunk{off: pos}
			for aAt[si] < n && (vi == len(video) || float64(aAt[si])*1024/mixRate*float64(fps) < float64(video[vi].at)) {
				if err := copySample(sounds[si].au[aAt[si]]); err != nil {
					return 0, err
				}
				c.n++
				aAt[si]++
			}
			if c.n > 0 {
				aChunks[si] = append(aChunks[si], c)
			}
		}
	}
	const unit = 1000 // video time steps per frame
	const movie = 48000
	dur := uint64(math.Round(seconds * movie))
	moov := [][]byte{fullBox("mvhd", 0, 0, u32(0), u32(0), u32(movie), u32(uint32(dur)), u32(0x10000), u16(0x100), make([]byte, 10), matrix(), make([]byte, 24), u32(uint32(2+len(sounds))))}

	sizes, keys, times := []uint32{}, []uint32{}, []uint32{}
	for i, v := range video {
		sizes = append(sizes, v.s.size)
		if v.s.key {
			keys = append(keys, uint32(i+1))
		}
		next := total
		if i+1 < len(video) {
			next = video[i+1].at
		}
		times = append(times, uint32((next-v.at)*unit))
	}
	moov = append(moov, mkTrack(1, "vide", "Screen", true, dur, uint32(fps*unit), uint64(total*unit), vw, vh, descs, times, sizes, keys, vChunks))
	for si, s := range sounds {
		sizes, times := []uint32{}, []uint32{}
		for _, a := range s.au {
			sizes = append(sizes, a.s.size)
			times = append(times, 1024)
		}
		moov = append(moov, mkTrack(uint32(si+2), "soun", s.name, si == 0, dur, mixRate, uint64(n*1024), 0, 0, [][]byte{s.desc}, times, sizes, nil, aChunks[si]))
	}
	w.Write(mkBox("moov", moov...))
	if err := w.Flush(); err != nil {
		return 0, err
	}
	var sz [8]byte
	binary.BigEndian.PutUint64(sz[:], uint64(pos-mdat))
	if _, err := of.WriteAt(sz[:], mdat+8); err != nil {
		return 0, err
	}
	if err := of.Close(); err != nil {
		return 0, err
	}
	for _, f := range in { // Windows can't replace a file that is open
		f.Close()
	}
	if err := os.Rename(tmp, out); err != nil {
		return 0, err
	}
	ok = true
	return seconds, nil
}

var errNothingLeft = errors.New("everything was cut, so there's no video")
var _ = io.EOF

type chunk struct {
	off  int64
	n    int
	desc int
}

func u16(v uint16) []byte { return binary.BigEndian.AppendUint16(nil, v) }
func u32(v uint32) []byte { return binary.BigEndian.AppendUint32(nil, v) }
func matrix() []byte {
	b := make([]byte, 36)
	binary.BigEndian.PutUint32(b, 0x10000)
	binary.BigEndian.PutUint32(b[16:], 0x10000)
	binary.BigEndian.PutUint32(b[32:], 0x40000000)
	return b
}

func mkBox(typ string, parts ...[]byte) []byte {
	n := 8
	for _, p := range parts {
		n += len(p)
	}
	b := append(u32(uint32(n)), typ...)
	for _, p := range parts {
		b = append(b, p...)
	}
	return b
}

func fullBox(typ string, ver byte, flags uint32, parts ...[]byte) []byte {
	return mkBox(typ, append([][]byte{u32(uint32(ver)<<24 | flags)}, parts...)...)
}

func mkTrack(id uint32, kind, name string, enabled bool, movieDur uint64, scale uint32, dur uint64, w, h uint32,
	descs [][]byte, times, sizes, keys []uint32, chunks []chunk) []byte {
	flags := uint32(2)
	if enabled { // players start with the enabled sound track; editors show them all
		flags = 3
	}
	vol := u16(0)
	head := fullBox("vmhd", 0, 1, make([]byte, 8))
	if kind == "soun" {
		vol = u16(0x100)
		head = fullBox("smhd", 0, 0, make([]byte, 4))
	}
	group := u16(0)
	if kind == "soun" {
		group = u16(1) // alternatives to each other
	}
	tkhd := fullBox("tkhd", 0, flags, u32(0), u32(0), u32(id), u32(0), u32(uint32(movieDur)), make([]byte, 8), u16(0), group, vol, u16(0), matrix(), u32(w), u32(h))
	run := func(v []uint32) []byte {
		var b []byte
		n := uint32(0)
		for i := 0; i < len(v); {
			j := i
			for j < len(v) && v[j] == v[i] {
				j++
			}
			b = append(append(b, u32(uint32(j-i))...), u32(v[i])...)
			n++
			i = j
		}
		return append(u32(n), b...)
	}
	stsz := append(u32(0), u32(uint32(len(sizes)))...)
	for _, s := range sizes {
		stsz = append(stsz, u32(s)...)
	}
	var sc []byte
	runs := uint32(0)
	co := u32(uint32(len(chunks)))
	for i, c := range chunks {
		if i == 0 || c.n != chunks[i-1].n || c.desc != chunks[i-1].desc {
			sc = append(append(append(sc, u32(uint32(i+1))...), u32(uint32(c.n))...), u32(uint32(c.desc+1))...)
			runs++
		}
		co = binary.BigEndian.AppendUint64(co, uint64(c.off))
	}
	stbl := [][]byte{
		fullBox("stsd", 0, 0, append([][]byte{u32(uint32(len(descs)))}, descs...)...),
		fullBox("stts", 0, 0, run(times)),
		fullBox("stsc", 0, 0, u32(runs), sc),
		fullBox("stsz", 0, 0, stsz),
		fullBox("co64", 0, 0, co),
	}
	if keys != nil {
		k := u32(uint32(len(keys)))
		for _, x := range keys {
			k = append(k, u32(x)...)
		}
		stbl = append(stbl, fullBox("stss", 0, 0, k))
	}
	mdhd := fullBox("mdhd", 1, 0, make([]byte, 16), u32(scale), binary.BigEndian.AppendUint64(nil, dur), u16(0x55C4), u16(0))
	hdlr := fullBox("hdlr", 0, 0, u32(0), []byte(kind), make([]byte, 12), append([]byte(name), 0))
	dinf := mkBox("dinf", fullBox("dref", 0, 0, u32(1), fullBox("url ", 0, 1)))
	udta := mkBox("udta", mkBox("name", []byte(name)))
	return mkBox("trak", tkhd, mkBox("mdia", mdhd, hdlr, mkBox("minf", head, dinf, mkBox("stbl", stbl...))), udta)
}
