package main

// Chrome's recorder writes files as a stream, so it never goes back to write the total
// length: MP4 headers say 0 and WebM has no length at all. Some players then show no
// length or can't seek. These fixes write the length in when a recording finishes.
// If a file doesn't look exactly as expected it is left as it is.

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
)

func fixMP4Duration(path string, seconds float64) error {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".mp4":
		if s, err := mp4Length(path); err == nil {
			seconds = s
		}
		return fixMP4(path, seconds)
	case ".webm":
		if s, err := webmLength(path); err == nil {
			seconds = s
		}
		return fixWebM(path, seconds)
	}
	return nil
}

// rewrite replaces the first headLen bytes of the file with newHead, via a temp file.
func rewrite(path string, headLen int64, newHead []byte) error {
	in, err := os.Open(path)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := path + ".fixing"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	_, err = out.Write(newHead)
	if err == nil {
		if _, err = in.Seek(headLen, io.SeekStart); err == nil {
			_, err = io.Copy(out, in)
		}
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	in.Close()
	if err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

// ---------- MP4 ----------

type box struct {
	typ        string
	start, end int // whole box
	hdr        int // header length
}

func readBoxes(b []byte, off, end int) ([]box, error) {
	var out []box
	for off < end {
		if end-off < 8 {
			return nil, errors.New("short box")
		}
		size := int(binary.BigEndian.Uint32(b[off:]))
		hdr := 8
		if size == 1 {
			if end-off < 16 {
				return nil, errors.New("short box")
			}
			size = int(binary.BigEndian.Uint64(b[off+8:]))
			hdr = 16
		} else if size == 0 {
			size = end - off
		}
		if size < hdr || off+size > end {
			return nil, errors.New("bad box size")
		}
		out = append(out, box{typ: string(b[off+4 : off+8]), start: off, end: off + size, hdr: hdr})
		off += size
	}
	return out, nil
}

func fixMP4(path string, seconds float64) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	head := make([]byte, 1<<20)
	n, _ := io.ReadFull(f, head)
	f.Close()
	head = head[:n]
	// Only the boxes at the start are needed: ftyp then moov.
	var top []box
	for off := 0; off+8 <= len(head); {
		size := int(binary.BigEndian.Uint32(head[off:]))
		if size < 8 || off+size > len(head) {
			break
		}
		top = append(top, box{typ: string(head[off+4 : off+8]), start: off, end: off + size, hdr: 8})
		if top[len(top)-1].typ == "moov" {
			break
		}
		off += size
	}
	if len(top) < 2 || top[len(top)-1].typ != "moov" {
		return errors.New("no moov box at the start")
	}
	moov := top[len(top)-1]
	mv := append([]byte(nil), head[moov.start:moov.end]...)
	kids, err := readBoxes(mv, moov.hdr, len(mv))
	if err != nil {
		return err
	}
	// Fragments must use offsets from their own moof, or moving them would break them.
	if i := bytes.Index(head[moov.end:], []byte("tfhd")); i >= 0 {
		flags := binary.BigEndian.Uint32(head[moov.end+i+4:]) & 0xFFFFFF
		if flags&0x1 != 0 {
			return errors.New("fragments use absolute offsets")
		}
	}

	var movieScale uint32
	put := func(b []byte, ver byte, at int, v float64) { // write a 32- or 64-bit duration
		if ver == 1 {
			binary.BigEndian.PutUint64(b[at:], uint64(math.Round(v)))
		} else {
			binary.BigEndian.PutUint32(b[at:], uint32(math.Min(math.Round(v), math.MaxUint32)))
		}
	}
	var mvex *box
	for i := range kids {
		k := &kids[i]
		p := k.start + k.hdr
		switch k.typ {
		case "mvhd":
			ver := mv[p]
			if ver == 1 {
				movieScale = binary.BigEndian.Uint32(mv[p+20:])
				put(mv, 1, p+24, seconds*float64(movieScale))
			} else {
				movieScale = binary.BigEndian.Uint32(mv[p+12:])
				put(mv, 0, p+16, seconds*float64(movieScale))
			}
		case "mvex":
			mvex = k
		}
	}
	if movieScale == 0 {
		return errors.New("no mvhd")
	}
	for _, k := range kids {
		if k.typ != "trak" {
			continue
		}
		tk, err := readBoxes(mv, k.start+k.hdr, k.end)
		if err != nil {
			return err
		}
		for _, t := range tk {
			p := t.start + t.hdr
			switch t.typ {
			case "tkhd":
				if mv[p] == 1 {
					put(mv, 1, p+28, seconds*float64(movieScale))
				} else {
					put(mv, 0, p+20, seconds*float64(movieScale))
				}
			case "mdia":
				md, err := readBoxes(mv, p, t.end)
				if err != nil {
					return err
				}
				for _, m := range md {
					q := m.start + m.hdr
					if m.typ != "mdhd" {
						continue
					}
					if mv[q] == 1 {
						put(mv, 1, q+28, seconds*float64(binary.BigEndian.Uint32(mv[q+20:])))
					} else {
						put(mv, 0, q+16, seconds*float64(binary.BigEndian.Uint32(mv[q+12:])))
					}
				}
			}
		}
	}

	// Add an mehd box (the whole length of a fragmented file) at the start of mvex.
	if mvex != nil {
		hasMehd := false
		if mk, err := readBoxes(mv, mvex.start+mvex.hdr, mvex.end); err == nil {
			for _, m := range mk {
				if m.typ == "mehd" {
					hasMehd = true
					put(mv, mv[m.start+m.hdr], m.start+m.hdr+4, seconds*float64(movieScale))
				}
			}
		}
		if !hasMehd && mvex.hdr == 8 && moov.hdr == 8 {
			mehd := make([]byte, 20)
			binary.BigEndian.PutUint32(mehd, 20)
			copy(mehd[4:], "mehd")
			mehd[8] = 1 // version 1: 64-bit
			binary.BigEndian.PutUint64(mehd[12:], uint64(math.Round(seconds*float64(movieScale))))
			at := mvex.start + mvex.hdr
			nv := append(append(append([]byte(nil), mv[:at]...), mehd...), mv[at:]...)
			binary.BigEndian.PutUint32(nv[mvex.start:], uint32(mvex.end-mvex.start+20))
			binary.BigEndian.PutUint32(nv[0:], uint32(len(nv)))
			mv = nv
		}
	}
	newHead := append(append([]byte(nil), head[:moov.start]...), mv...)
	return rewrite(path, int64(moov.end), newHead)
}

// ---------- WebM ----------

// readVint reads an EBML variable-length number. With keepMarker it returns an element ID.
func readVint(b []byte, keepMarker bool) (val uint64, n int, unknown bool) {
	if len(b) == 0 || b[0] == 0 {
		return 0, 0, false
	}
	n = 1
	for mask := byte(0x80); b[0]&mask == 0; mask >>= 1 {
		n++
	}
	if n > 8 || len(b) < n {
		return 0, 0, false
	}
	first := b[0]
	if !keepMarker {
		first &= byte(0xFF >> n)
	}
	val = uint64(first)
	allOnes := first == byte(0xFF>>n)
	for i := 1; i < n; i++ {
		val = val<<8 | uint64(b[i])
		allOnes = allOnes && b[i] == 0xFF
	}
	return val, n, allOnes && !keepMarker
}

func fixWebM(path string, seconds float64) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	head := make([]byte, 64<<10)
	n, _ := io.ReadFull(f, head)
	f.Close()
	head = head[:n]

	// EBML header
	id, l, _ := readVint(head, true)
	if id != 0x1A45DFA3 {
		return errors.New("not a WebM file")
	}
	size, sl, _ := readVint(head[l:], false)
	off := l + sl + int(size)
	// Segment: must be "unknown size" so inserting bytes needs no other changes.
	id, l, _ = readVint(head[off:], true)
	if id != 0x18538067 {
		return errors.New("no Segment")
	}
	_, sl, unknown := readVint(head[off+l:], false)
	if !unknown {
		return errors.New("Segment has a fixed size")
	}
	off += l + sl
	for off < len(head) {
		id, l, _ = readVint(head[off:], true)
		size, sl, unk := readVint(head[off+l:], false)
		if l == 0 || sl == 0 || unk {
			return errors.New("no Info element found")
		}
		body := off + l + sl
		end := body + int(size)
		if end > len(head) {
			return errors.New("Info too far in")
		}
		switch id {
		case 0x114D9B74, 0x1C53BB6B: // SeekHead or Cues hold positions that would shift
			return errors.New("file has a SeekHead or Cues")
		case 0x1F43B675: // Cluster before Info
			return errors.New("no Info before the first Cluster")
		case 0x1549A966: // Info
			scale := uint64(1000000)
			var kept []byte
			for p := body; p < end; {
				cid, cl, _ := readVint(head[p:], true)
				cs, csl, _ := readVint(head[p+cl:], false)
				if cl == 0 || csl == 0 || p+cl+csl+int(cs) > end {
					return errors.New("bad Info")
				}
				data := head[p+cl+csl : p+cl+csl+int(cs)]
				if cid == 0x2AD7B1 { // TimecodeScale
					scale = 0
					for _, c := range data {
						scale = scale<<8 | uint64(c)
					}
				}
				if cid != 0x4489 { // drop any old Duration
					kept = append(kept, head[p:p+cl+csl+int(cs)]...)
				}
				p += cl + csl + int(cs)
			}
			if scale == 0 {
				return errors.New("bad TimecodeScale")
			}
			dur := make([]byte, 11)
			dur[0], dur[1], dur[2] = 0x44, 0x89, 0x88 // Duration, 8-byte float
			binary.BigEndian.PutUint64(dur[3:], math.Float64bits(seconds*1e9/float64(scale)))
			content := append(kept, dur...)
			// Info ID + an 8-byte size + content
			info := []byte{0x15, 0x49, 0xA9, 0x66, 0x01, 0, 0, 0, 0, 0, 0, 0}
			binary.BigEndian.PutUint64(info[4:], uint64(len(content)))
			info[4] = 0x01
			info = append(info, content...)
			newHead := append(append([]byte(nil), head[:off]...), info...)
			return rewrite(path, int64(end), newHead)
		}
		off = end
	}
	return errors.New("no Info element found")
}

// ---------- the real length, from the file's own timestamps ----------

// mp4Length is the length of a finished MP4 (see mp4join.go).
func mp4Length(path string) (float64, error) { return mp4Seconds(path) }

// webmLength finds the time of the last block, plus one frame.
func webmLength(path string) (float64, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	st, _ := f.Stat()
	size := st.Size()
	buf := make([]byte, 16)
	readEl := func(pos int64) (id uint64, n int, sz uint64, unknown bool, ok bool) {
		m, _ := f.ReadAt(buf, pos)
		id, l, _ := readVint(buf[:m], true)
		if l == 0 {
			return
		}
		s, sl, unk := readVint(buf[l:m], false)
		if sl == 0 {
			return
		}
		return id, l + sl, s, unk, true
	}
	id, n, sz, _, ok := readEl(0)
	if !ok || id != 0x1A45DFA3 {
		return 0, errors.New("not WebM")
	}
	pos := int64(n) + int64(sz)
	id, n, _, _, ok = readEl(pos)
	if !ok || id != 0x18538067 {
		return 0, errors.New("no Segment")
	}
	pos += int64(n)
	scale := uint64(1000000)
	var cluster uint64
	last := map[uint64][2]int64{} // track → last two block times
	readUint := func(pos int64, n uint64) uint64 {
		b := make([]byte, n)
		f.ReadAt(b, pos)
		var v uint64
		for _, c := range b {
			v = v<<8 | uint64(c)
		}
		return v
	}
	block := func(pos int64) {
		b := make([]byte, 12)
		m, _ := f.ReadAt(b, pos)
		tr, l, _ := readVint(b[:m], false)
		if l == 0 || m < l+2 {
			return
		}
		t := int64(cluster) + int64(int16(binary.BigEndian.Uint16(b[l:])))
		p := last[tr]
		last[tr] = [2]int64{p[1], t}
	}
	for pos < size {
		id, n, sz, unk, ok := readEl(pos)
		if !ok {
			break
		}
		body := pos + int64(n)
		switch id {
		case 0x1F43B675, 0xA0: // Cluster, BlockGroup: go inside
			pos = body
			continue
		case 0x1549A966: // Info: go inside for TimecodeScale
			pos = body
			continue
		case 0x2AD7B1:
			scale = readUint(body, sz)
		case 0xE7:
			cluster = readUint(body, sz)
		case 0xA3, 0xA1:
			block(body)
		}
		if unk {
			break
		}
		pos = body + int64(sz)
	}
	var best float64
	for _, t := range last {
		frame := t[1] - t[0]
		if frame <= 0 || frame > 1000 {
			frame = 0
		}
		best = math.Max(best, float64(t[1]+frame)*float64(scale)/1e9)
	}
	if best <= 0 || scale == 0 {
		return 0, errors.New("no blocks")
	}
	return best, nil
}
