package flvfix

// H.264 parameter-set id renumbering.
//
// Some encoders give every IDR a fresh seq_parameter_set_id and
// pic_parameter_set_id while the parameter sets themselves stay the same. For
// a CAVLC stream whose sequence header holds one SPS and one PPS, the
// sanitizer renumbers both to 0 in the sequence header, in in-band parameter
// sets and in every slice header, so the stream reads as one configuration.
// CABAC streams are left as they are: their slice data is byte-aligned after
// the header, so an id cannot change width without parsing the whole header.

const (
	nalSlice      = 1
	nalSlicePartA = 2
	nalIDRSlice   = 5
	nalSPS        = 7
	nalPPS        = 8

	// idPrefixBytes bounds the escaped bytes read to find a slice's
	// pic_parameter_set_id: first_mb_in_slice, slice_type and the id are at
	// most 61 bits, which fit with room for emulation-prevention bytes.
	idPrefixBytes = 16
)

// canonicalAVCConfig returns a classic-FLV AVC sequence-header payload with
// its parameter-set ids renumbered to 0, and the NAL length-field size of the
// stream. ok is false when the config is not eligible: not AVC, CABAC, more or
// fewer than one SPS and one PPS, or unparsable. out aliases p when the ids
// are already 0.
func canonicalAVCConfig(p []byte) (out []byte, nalLen int, ok bool) {
	if len(p) < 5 || p[0]&0x80 != 0 || p[0]&0x0f != 7 || p[1] != 0 {
		return nil, 0, false
	}
	avcc := p[5:]
	if len(avcc) < 7 || avcc[5]&0x1f != 1 {
		return nil, 0, false
	}
	nalLen = int(avcc[4]&0x03) + 1
	spsLen := be16(avcc[6:8])
	spsEnd := 8 + spsLen
	if spsEnd+3 > len(avcc) || avcc[spsEnd] != 1 {
		return nil, 0, false
	}
	ppsLen := be16(avcc[spsEnd+1 : spsEnd+3])
	ppsEnd := spsEnd + 3 + ppsLen
	if ppsEnd > len(avcc) {
		return nil, 0, false
	}
	sps, pps := avcc[8:spsEnd], avcc[spsEnd+3:ppsEnd]
	if len(sps) < 1 || sps[0]&0x1f != nalSPS || len(pps) < 1 || pps[0]&0x1f != nalPPS || !ppsIsCAVLC(pps) {
		return nil, 0, false
	}
	newSPS, ch1, ok1 := renumberParamSet(sps)
	newPPS, ch2, ok2 := renumberParamSet(pps)
	if !ok1 || !ok2 {
		return nil, 0, false
	}
	if !ch1 && !ch2 {
		return p, nalLen, true
	}
	out = make([]byte, 0, len(p))
	out = append(out, p[:5+6]...) // FLV video header, avcC up to numOfSequenceParameterSets
	out = append(out, byte(len(newSPS)>>8), byte(len(newSPS)))
	out = append(out, newSPS...)
	out = append(out, 1, byte(len(newPPS)>>8), byte(len(newPPS)))
	out = append(out, newPPS...)
	out = append(out, avcc[ppsEnd:]...)
	return out, nalLen, true
}

// ppsIsCAVLC reports whether a PPS NAL selects CAVLC entropy coding.
func ppsIsCAVLC(pps []byte) bool {
	r := bitReader{b: unescapeRBSP(pps[1:min(len(pps), 1+idPrefixBytes)])}
	r.ue() // pic_parameter_set_id
	r.ue() // seq_parameter_set_id
	flag := r.bit()
	return !r.bad && flag == 0
}

// renumberParamSet returns an SPS or PPS NAL with its ids set to 0.
func renumberParamSet(nal []byte) (out []byte, changed, ok bool) {
	switch nal[0] & 0x1f {
	case nalSPS:
		// profile_idc, constraint flags and level_idc precede the id.
		return zeroUEFields(nal, 24, []bool{true})
	case nalPPS:
		return zeroUEFields(nal, 0, []bool{true, true})
	}
	return nal, false, true
}

// canonicalAVCFrame renumbers the parameter-set ids in a classic-FLV AVC
// coded-frame payload: every slice header's pic_parameter_set_id and the ids
// of in-band SPS and PPS NALs. It returns nil when nothing needed changing or
// the payload does not parse.
func canonicalAVCFrame(p []byte, nalLen int) []byte {
	if len(p) < 5 || p[1] != 1 {
		return nil
	}
	var out []byte
	pos := 5
	for pos < len(p) {
		if pos+nalLen > len(p) {
			return nil
		}
		n := 0
		for _, c := range p[pos : pos+nalLen] {
			n = n<<8 | int(c)
		}
		start := pos + nalLen
		if n <= 0 || start+n > len(p) {
			return nil
		}
		nal := p[start : start+n]
		var repl []byte
		changed := false
		switch nal[0] & 0x1f {
		case nalSlice, nalSlicePartA, nalIDRSlice:
			// first_mb_in_slice and slice_type precede the PPS id.
			repl, changed, _ = zeroUEFields(nal, 0, []bool{false, false, true})
		case nalSPS, nalPPS:
			repl, changed, _ = renumberParamSet(nal)
		}
		if !changed {
			repl = nil
		} else if len(repl) >= 1<<(8*nalLen) {
			return nil
		}
		if repl != nil && out == nil {
			out = make([]byte, 0, len(p)+8)
			out = append(out, p[:pos]...)
		}
		if out != nil {
			if repl == nil {
				repl = nal
			}
			for i := nalLen - 1; i >= 0; i-- {
				out = append(out, byte(len(repl)>>(8*i)))
			}
			out = append(out, repl...)
		}
		pos = start + n
	}
	return out
}

// zeroUEFields rewrites a NAL whose RBSP opens with prefixBits fixed bits and
// then a run of ue(v) fields, setting each field flagged in zero to 0 and
// keeping the rest of the RBSP. changed is false, with nal returned as is, when
// the flagged fields are already 0; ok is false when the NAL does not parse.
func zeroUEFields(nal []byte, prefixBits int, zero []bool) (out []byte, changed, ok bool) {
	if len(nal) < 2 {
		return nil, false, false
	}
	// Read the fields from a short prefix first: most NALs need no rewrite.
	r := bitReader{b: unescapeRBSP(nal[1:min(len(nal), 1+idPrefixBytes)])}
	r.skip(prefixBits)
	needed := false
	for _, z := range zero {
		if v := r.ue(); z && v != 0 {
			needed = true
		}
	}
	if r.bad {
		return nil, false, false
	}
	if !needed {
		return nal, false, true
	}

	rbsp := unescapeRBSP(nal[1:])
	stop := lastOneBit(rbsp)
	r = bitReader{b: rbsp}
	var w bitWriter
	w.copyBits(rbsp, 0, prefixBits)
	r.skip(prefixBits)
	for _, z := range zero {
		v := r.ue()
		if z {
			v = 0
		}
		w.ue(v)
	}
	if r.bad || stop < r.pos {
		return nil, false, false
	}
	w.copyBits(rbsp, r.pos, stop)
	w.bits(1, 1) // rbsp_stop_one_bit, then alignment zeros
	out = make([]byte, 1, len(nal)+4)
	out[0] = nal[0]
	return escapeRBSP(out, w.buf), true, true
}

// lastOneBit returns the bit index of the last set bit in b (the RBSP stop
// bit), or -1 when b is all zeros.
func lastOneBit(b []byte) int {
	for i := len(b) - 1; i >= 0; i-- {
		if c := b[i]; c != 0 {
			tz := 0
			for c&1 == 0 {
				c >>= 1
				tz++
			}
			return i*8 + 7 - tz
		}
	}
	return -1
}

// unescapeRBSP removes emulation-prevention bytes (the 03 in 00 00 03).
func unescapeRBSP(b []byte) []byte {
	out := make([]byte, 0, len(b))
	zeros := 0
	for _, c := range b {
		if zeros >= 2 && c == 3 {
			zeros = 0
			continue
		}
		out = append(out, c)
		if c == 0 {
			zeros++
		} else {
			zeros = 0
		}
	}
	return out
}

// escapeRBSP appends rbsp to dst with emulation-prevention bytes inserted.
func escapeRBSP(dst, rbsp []byte) []byte {
	zeros := 0
	for _, c := range rbsp {
		if zeros >= 2 && c <= 3 {
			dst = append(dst, 3)
			zeros = 0
		}
		dst = append(dst, c)
		if c == 0 {
			zeros++
		} else {
			zeros = 0
		}
	}
	return dst
}

type bitReader struct {
	b   []byte
	pos int
	bad bool
}

func (r *bitReader) bit() uint32 {
	if r.pos >= len(r.b)*8 {
		r.bad = true
		return 0
	}
	v := uint32(r.b[r.pos>>3]>>(7-r.pos&7)) & 1
	r.pos++
	return v
}

func (r *bitReader) skip(n int) {
	r.pos += n
	if r.pos > len(r.b)*8 {
		r.bad = true
	}
}

// ue reads an Exp-Golomb ue(v) value.
func (r *bitReader) ue() uint32 {
	zeros := 0
	for r.bit() == 0 {
		if r.bad || zeros >= 31 {
			r.bad = true
			return 0
		}
		zeros++
	}
	v := uint32(0)
	for range zeros {
		v = v<<1 | r.bit()
	}
	return 1<<zeros - 1 + v
}

type bitWriter struct {
	buf []byte
	n   int // bits written
}

// bits writes the low n bits of v, most significant first (n <= 32).
func (w *bitWriter) bits(v uint32, n int) {
	for n > 0 {
		if w.n&7 == 0 {
			w.buf = append(w.buf, 0)
		}
		free := 8 - w.n&7
		take := min(free, n)
		chunk := byte(v >> (n - take) & (1<<take - 1))
		w.buf[len(w.buf)-1] |= chunk << (free - take)
		w.n += take
		n -= take
	}
}

func (w *bitWriter) ue(v uint32) {
	x := uint64(v) + 1
	l := 0
	for t := x; t > 1; t >>= 1 {
		l++
	}
	w.bits(0, l)
	w.bits(uint32(x), l+1)
}

// copyBits appends bits [from, to) of src.
func (w *bitWriter) copyBits(src []byte, from, to int) {
	for from < to && from&7 != 0 {
		w.bits(uint32(src[from>>3]>>(7-from&7))&1, 1)
		from++
	}
	for ; from+8 <= to; from += 8 {
		w.bits(uint32(src[from>>3]), 8)
	}
	for ; from < to; from++ {
		w.bits(uint32(src[from>>3]>>(7-from&7))&1, 1)
	}
}
