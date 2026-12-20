package main

import (
	"bytes"
	"encoding/binary"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"
)

// resource is one thing inside an exe: kind 3 = picture, 14 = icon,
// 16 = version information, 24 = manifest.
type resource struct {
	kind, id uint32
	data     []byte
}

// setupManifest makes Windows draw the setup program's boxes in today's
// style, sharp on every screen, and without asking for an administrator.
const setupManifest = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<assembly xmlns="urn:schemas-microsoft-com:asm.v1" manifestVersion="1.0">
<dependency><dependentAssembly><assemblyIdentity type="win32" name="Microsoft.Windows.Common-Controls" version="6.0.0.0" processorArchitecture="*" publicKeyToken="6595b64144ccf1df" language="*"/></dependentAssembly></dependency>
<trustInfo xmlns="urn:schemas-microsoft-com:asm.v3"><security><requestedPrivileges><requestedExecutionLevel level="asInvoker" uiAccess="false"/></requestedPrivileges></security></trustInfo>
<application xmlns="urn:schemas-microsoft-com:asm.v3"><windowsSettings>
<dpiAware xmlns="http://schemas.microsoft.com/SMI/2005/WindowsSettings">true/pm</dpiAware>
<dpiAwareness xmlns="http://schemas.microsoft.com/SMI/2016/WindowsSettings">PerMonitorV2</dpiAwareness>
</windowsSettings></application>
<compatibility xmlns="urn:schemas-microsoft-com:compatibility.v1"><application><supportedOS Id="{8e0f7a12-bfb3-4fe8-b9a5-48fd50a15a9a}"/></application></compatibility>
</assembly>`

// versionInfo is what Windows shows under Properties > Details.
func versionInfo(version, what, file string) []byte {
	le := binary.LittleEndian
	z := func(s string) []byte {
		var b bytes.Buffer
		_ = binary.Write(&b, le, append(utf16.Encode([]rune(s)), 0))
		return b.Bytes()
	}
	pad := func(b *bytes.Buffer) {
		for b.Len()%4 != 0 {
			b.WriteByte(0)
		}
	}
	// A block: its size, the size of its value, text or not, its name, value, blocks inside.
	block := func(key string, valueLen int, text uint16, value []byte, kids ...[]byte) []byte {
		var b bytes.Buffer
		_ = binary.Write(&b, le, []uint16{0, uint16(valueLen), text})
		b.Write(z(key))
		pad(&b)
		b.Write(value)
		for _, k := range kids {
			pad(&b)
			b.Write(k)
		}
		out := b.Bytes()
		le.PutUint16(out, uint16(len(out)))
		return out
	}
	var n [4]uint32
	for i, p := range strings.Split(version, ".") {
		if v, err := strconv.Atoi(p); err == nil && i < 4 {
			n[i] = uint32(v)
		}
	}
	hi, lo := n[0]<<16|n[1], n[2]<<16|n[3]
	var fixed bytes.Buffer
	_ = binary.Write(&fixed, le, []uint32{0xFEEF04BD, 0x10000, hi, lo, hi, lo, 0x3F, 0, 0x40004, 1, 0, 0, 0})
	var strs [][]byte
	for _, kv := range [][2]string{{"CompanyName", "SwiftGet"}, {"FileDescription", what}, {"FileVersion", version},
		{"LegalCopyright", "Free software under the GNU GPL v3"}, {"OriginalFilename", file}, {"ProductName", "SwiftGet"}, {"ProductVersion", version}} {
		strs = append(strs, block(kv[0], len([]rune(kv[1]))+1, 1, z(kv[1])))
	}
	return block("VS_VERSION_INFO", fixed.Len(), 0, fixed.Bytes(),
		block("StringFileInfo", 0, 1, nil, block("040904B0", 0, 1, nil, strs...)),
		block("VarFileInfo", 0, 1, nil, block("Translation", 4, 0, []byte{0x09, 0x04, 0xB0, 0x04})))
}

// syso wraps an .ico file as Windows resources (icon group number 3, which is
// the one the Wails window looks for) in an object file Go links into the exe.
func syso(ico []byte, more ...resource) []byte {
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

	var all []resource
	for i, im := range imgs {
		all = append(all, resource{3, uint32(i + 1), im.data})
	}
	all = append(all, resource{14, 3, grp.Bytes()})
	all = append(all, more...)
	sort.SliceStable(all, func(i, j int) bool { return all[i].kind < all[j].kind }) // Windows wants them in order
	var kinds []uint32
	count := map[uint32]int{}
	for _, r := range all {
		if count[r.kind] == 0 {
			kinds = append(kinds, r.kind)
		}
		count[r.kind]++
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
	const langSize = 16 + 8
	at := 16 + 8*len(kinds)
	var root [][2]uint32
	for _, k := range kinds {
		root = append(root, [2]uint32{k, uint32(at) | sub})
		at += 16 + 8*count[k]
	}
	langsAt := at
	entriesAt := langsAt + len(all)*langSize
	dataAt := entriesAt + len(all)*16

	dir(root)
	i := 0
	for _, k := range kinds {
		var es [][2]uint32
		for ; i < len(all) && all[i].kind == k; i++ {
			es = append(es, [2]uint32{all[i].id, uint32(langsAt+i*langSize) | sub})
		}
		dir(es)
	}
	for i := range all {
		dir([][2]uint32{{lang, uint32(entriesAt + i*16)}})
	}
	at = dataAt
	for _, r := range all {
		relocs = append(relocs, uint32(sec.Len()))
		_ = binary.Write(&sec, le, []uint32{uint32(at), uint32(len(r.data)), 0, 0})
		at += (len(r.data) + 7) &^ 7
	}
	for _, r := range all {
		sec.Write(r.data)
		sec.Write(make([]byte, ((len(r.data)+7)&^7)-len(r.data)))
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
