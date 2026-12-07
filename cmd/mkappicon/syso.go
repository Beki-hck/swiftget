package main

import (
	"bytes"
	"encoding/binary"
)

// syso wraps an .ico file as Windows resources (icon group number 3, which is
// the one the Wails window looks for) in an object file Go links into the exe.
func syso(ico []byte) []byte {
	le := binary.LittleEndian
	n := int(le.Uint16(ico[4:]))
	type img struct {
		dirEntry []byte // 16 bytes of the .ico directory
		data     []byte
	}
	imgs := make([]img, n)
	for i := 0; i < n; i++ {
		e := ico[6+16*i : 6+16*i+16]
		size, off := le.Uint32(e[8:]), le.Uint32(e[12:])
		imgs[i] = img{e, ico[off : off+size]}
	}
	// The group: like the .ico directory, but numbers instead of file places.
	var grp bytes.Buffer
	_ = binary.Write(&grp, le, []uint16{0, 1, uint16(n)})
	for i, im := range imgs {
		grp.Write(im.dirEntry[:12])
		_ = binary.Write(&grp, le, uint16(i+1))
	}

	// Resource tree: type -> name -> language -> data.
	const lang = 0x0409
	var sec bytes.Buffer
	var relocs []uint32 // places in sec that hold a data place (fixed up by the linker)
	dir := func(entries [][2]uint32) {
		_ = binary.Write(&sec, le, []uint32{0, 0})
		_ = binary.Write(&sec, le, []uint16{0, 0, 0, uint16(len(entries))})
		for _, e := range entries {
			_ = binary.Write(&sec, le, e)
		}
	}
	const sub = 0x80000000
	// Sizes: a directory is 16 + 8 per entry.
	rootSize := 16 + 8*2
	iconTypeSize := 16 + 8*n
	grpTypeSize := 16 + 8
	langSize := 16 + 8
	iconTypeAt := rootSize
	grpTypeAt := iconTypeAt + iconTypeSize
	langsAt := grpTypeAt + grpTypeSize // n+1 language directories
	entriesAt := langsAt + (n+1)*langSize
	dataAt := entriesAt + (n+1)*16

	dir([][2]uint32{{3, uint32(iconTypeAt) | sub}, {14, uint32(grpTypeAt) | sub}})
	var ie [][2]uint32
	for i := 0; i < n; i++ {
		ie = append(ie, [2]uint32{uint32(i + 1), uint32(langsAt+i*langSize) | sub})
	}
	dir(ie)
	dir([][2]uint32{{3, uint32(langsAt+n*langSize) | sub}})
	for i := 0; i <= n; i++ {
		dir([][2]uint32{{lang, uint32(entriesAt + i*16)}})
	}
	blobs := make([][]byte, 0, n+1)
	for _, im := range imgs {
		blobs = append(blobs, im.data)
	}
	blobs = append(blobs, grp.Bytes())
	at := dataAt
	var places []int
	for _, b := range blobs {
		places = append(places, at)
		at += (len(b) + 7) &^ 7
	}
	for i, b := range blobs {
		relocs = append(relocs, uint32(sec.Len()))
		_ = binary.Write(&sec, le, []uint32{uint32(places[i]), uint32(len(b)), 0, 0})
	}
	for _, b := range blobs {
		sec.Write(b)
		sec.Write(make([]byte, ((len(b)+7)&^7)-len(b)))
	}

	// COFF object: header, one ".rsrc" section, its fix-ups, one symbol.
	var o bytes.Buffer
	secAt := 20 + 40
	relAt := secAt + sec.Len()
	symAt := relAt + 10*len(relocs)
	_ = binary.Write(&o, le, uint16(0x8664))                                   // amd64
	_ = binary.Write(&o, le, uint16(1))                                        // sections
	_ = binary.Write(&o, le, []uint32{0, uint32(symAt), 1})                    // time, symbols at, count
	_ = binary.Write(&o, le, []uint16{0, 0})                                   // optional header, flags
	o.WriteString(".rsrc\x00\x00\x00")                                         // name
	_ = binary.Write(&o, le, []uint32{0, 0, uint32(sec.Len()), uint32(secAt)}) // vsize, vaddr, size, at
	_ = binary.Write(&o, le, []uint32{uint32(relAt), 0})                       // relocations at, line numbers
	_ = binary.Write(&o, le, []uint16{uint16(len(relocs)), 0})
	_ = binary.Write(&o, le, uint32(0x40000040)) // initialized data, readable
	o.Write(sec.Bytes())
	for _, r := range relocs {
		_ = binary.Write(&o, le, r)
		_ = binary.Write(&o, le, uint32(0)) // symbol 0 (.rsrc)
		_ = binary.Write(&o, le, uint16(3)) // IMAGE_REL_AMD64_ADDR32NB
	}
	o.WriteString(".rsrc\x00\x00\x00")
	_ = binary.Write(&o, le, uint32(0))
	_ = binary.Write(&o, le, int16(1))
	_ = binary.Write(&o, le, uint16(0))
	o.Write([]byte{3, 0})               // static, no extra
	_ = binary.Write(&o, le, uint32(4)) // empty string table
	return o.Bytes()
}
