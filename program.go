package main

import (
	"debug/dwarf"
	"debug/elf"
	"encoding/binary"
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/ianlancetaylor/demangle"
)

// Part is one function or variable of the finished program.
type Part struct {
	Name  string
	Addr  uint64
	Size  uint64
	Flash bool   // takes room in the flash
	RAM   bool   // takes room in the RAM
	File  string // where it was written, if the compiler left a note
	Line  int
	Const bool // never changes
	Owner string
}

// Text is a string that was found in the RAM.
type Text struct {
	Value string
	Size  int
}

// Program is what the compiler made of a sketch.
type Program struct {
	Machine    elf.Machine
	Flash, RAM uint64
	Parts      []Part
	Texts      []Text
}

type place struct{ flash, ram bool }

// where tells which memory a section fills. Start values of variables take both.
func where(f *elf.File, s *elf.Section) place {
	if s.Flags&elf.SHF_ALLOC == 0 || s.Size == 0 {
		return place{}
	}
	stored := s.Type != elf.SHT_NOBITS
	switch f.Machine {
	case elf.EM_AVR:
		if s.Name == ".eeprom" || s.Name == ".fuse" || s.Name == ".lock" || s.Name == ".signature" {
			return place{}
		}
		return place{stored, s.Addr >= 0x800000 && s.Addr < 0x810000}
	case elf.EM_XTENSA, elf.EM_RISCV:
		// The two cores of Espressif use fixed names
		n := s.Name
		switch {
		case strings.HasSuffix(n, "_dummy") || strings.Contains(n, "dummy") || strings.HasPrefix(n, ".rtc") || n == ".iram0.text_end" || n == ".dram0.heap_start":
			return place{}
		case strings.HasPrefix(n, ".dram0.") || n == ".data" || n == ".bss" || n == ".rodata" || n == ".noinit":
			return place{stored, true}
		default:
			return place{stored, false}
		}
	default:
		ram := s.Addr >= 0x20000000 && s.Addr < 0x40000000
		if !stored && !ram || strings.Contains(s.Name, "heap") || strings.Contains(s.Name, "stack") {
			return place{}
		}
		return place{stored, ram}
	}
}

// Read takes a finished .elf file apart. What was written in the project folder is the sketch.
func Read(name, project string) (*Program, error) {
	f, err := elf.Open(name)
	if err != nil {
		return nil, fmt.Errorf("%s is not a finished program: %v", name, err)
	}
	defer f.Close()
	p := &Program{Machine: f.Machine}
	in := map[elf.SectionIndex]place{}
	for i, s := range f.Sections {
		w := where(f, s)
		in[elf.SectionIndex(i)] = w
		if w.flash {
			p.Flash += s.Size
		}
		if w.ram {
			p.RAM += s.Size
		}
	}
	symbols, err := f.Symbols()
	if err != nil {
		return nil, fmt.Errorf("%s has no names in it, so nothing can be told about it", name)
	}
	notes := readNotes(f)

	bySection := map[elf.SectionIndex][]elf.Symbol{}
	for _, s := range symbols {
		kind := elf.ST_TYPE(s.Info)
		if s.Size == 0 || (kind != elf.STT_FUNC && kind != elf.STT_OBJECT && kind != elf.STT_NOTYPE) {
			continue
		}
		if w := in[s.Section]; w.flash || w.ram {
			bySection[s.Section] = append(bySection[s.Section], s)
		}
	}
	for i, s := range f.Sections {
		index := elf.SectionIndex(i)
		w := in[index]
		if !w.flash && !w.ram {
			continue
		}
		list := bySection[index]
		sort.SliceStable(list, func(a, b int) bool {
			x, y := list[a].Value&^thumb(f), list[b].Value&^thumb(f)
			if x != y {
				return x < y
			}
			return list[a].Size > list[b].Size
		})
		var data []byte
		if s.Type != elf.SHT_NOBITS {
			data, _ = s.Data()
		}
		at := s.Addr
		end := s.Addr + s.Size
		var free uint64
		gap := func(to uint64) {
			if to <= at {
				return
			}
			rest := to - at
			if w.ram && data != nil {
				found, used := findTexts(data[at-s.Addr : to-s.Addr])
				p.Texts = append(p.Texts, found...)
				if used > 0 {
					p.Parts = append(p.Parts, Part{Name: "texts", Addr: at, Size: uint64(used), Flash: w.flash, RAM: true, Owner: "texts in quotes"})
					rest -= uint64(used)
				}
			}
			free += rest
		}
		for _, one := range list {
			start := one.Value &^ thumb(f)
			stop := start + one.Size
			if stop <= at || start >= end {
				continue // another name for the same thing
			}
			if stop > end {
				stop = end
			}
			gap(start)
			if start < at {
				start = at
			}
			part := Part{Name: clean(one.Name), Addr: start, Size: stop - start, Flash: w.flash, RAM: w.ram}
			if elf.ST_TYPE(one.Info) == elf.STT_OBJECT {
				if v, ok := notes.variables[one.Value]; ok {
					part.File, part.Line, part.Const = v.file, v.line, v.constant
				}
			} else {
				part.File, part.Line = notes.lookup(one.Value &^ thumb(f))
			}
			part.Owner = owner(part, one.Name, project)
			if elf.ST_TYPE(one.Info) == elf.STT_OBJECT {
				p.Parts = append(p.Parts, part)
			} else {
				p.Parts = append(p.Parts, notes.split(part, project)...)
			}
			at = stop
		}
		gap(end)
		if free > 0 {
			p.Parts = append(p.Parts, Part{Name: s.Name + " without a name", Size: free, Flash: w.flash, RAM: w.ram, Owner: unnamed(s.Name)})
		}
	}
	return p, nil
}

func unnamed(section string) string {
	if section == ".ota" || section == ".partition" {
		return "loader for updates"
	}
	return "start-up and tables"
}

// On ARM the lowest bit of an address says which kind of code it is.
func thumb(f *elf.File) uint64 {
	if f.Machine == elf.EM_ARM {
		return 1
	}
	return 0
}

var suffix = regexp.MustCompile(`\.(?:lto_priv|constprop|isra|part|cold)(?:\.\d+)*|\.\d+$`)

func clean(name string) string {
	name = suffix.ReplaceAllString(name, "")
	return demangle.Filter(name, demangle.NoParams)
}

// findTexts reads what looks like strings with a 0 at the end.
func findTexts(data []byte) (found []Text, used int) {
	start := 0
	for i, c := range data {
		if c != 0 {
			continue
		}
		piece := data[start:i]
		good := len(piece) >= 2
		letters := 0
		for _, b := range piece {
			if b >= 0x20 && b < 0x7f || b == '\n' || b == '\r' || b == '\t' || b >= 0x80 {
				if b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b == ' ' || b == '%' || b >= '0' && b <= '9' {
					letters++
				}
			} else {
				good = false
			}
		}
		if good && letters*2 >= len(piece) {
			found = append(found, Text{string(piece), len(piece) + 1})
			used += len(piece) + 1
		}
		start = i + 1
	}
	return found, used
}

// ---- the notes that the compiler leaves for debuggers

type variable struct {
	file     string
	line     int
	constant bool
}

type row struct {
	addr uint64
	file string
	line int
	end  bool
}

type notes struct {
	variables map[uint64]variable
	rows      []row
}

func (n *notes) lookup(addr uint64) (string, int) {
	i := sort.Search(len(n.rows), func(i int) bool { return n.rows[i].addr > addr })
	for i--; i >= 0; i-- {
		if n.rows[i].end {
			if n.rows[i].addr == addr && i > 0 && n.rows[i-1].addr == addr {
				continue
			}
			return "", 0
		}
		return n.rows[i].file, n.rows[i].line
	}
	return "", 0
}

// split gives every piece of a function to whoever wrote it. The compiler puts small functions into
// the ones that call them, so that main often holds half of a library.
func (n *notes) split(p Part, project string) []Part {
	if p.Owner == "printf" || p.Owner == "malloc" || p.Owner == "math of the compiler" {
		return []Part{p}
	}
	end := p.Addr + p.Size
	i := sort.Search(len(n.rows), func(i int) bool { return n.rows[i].addr > p.Addr })
	sizes := map[string]uint64{}
	spots := map[string]row{}
	now, at := p.Owner, p.Addr
	for ; i <= len(n.rows); i++ {
		to := end
		if i < len(n.rows) && n.rows[i].addr < end {
			to = n.rows[i].addr
		}
		sizes[now] += to - at
		at = to
		if to == end {
			break
		}
		r := n.rows[i]
		if r.end || r.file == "" {
			continue
		}
		// Headers of the compiler say nothing about who used them, so the piece before decides
		if o := owner(Part{File: r.file}, "", project); o != "not known" {
			now = o
			if _, ok := spots[o]; !ok {
				spots[o] = r
			}
		}
	}
	var out []Part
	for o, size := range sizes {
		if size == 0 {
			continue
		}
		one := p
		one.Owner, one.Size = o, size
		if o != p.Owner {
			one.File, one.Line = spots[o].file, spots[o].line
		}
		out = append(out, one)
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Owner < out[b].Owner })
	return out
}

func readNotes(f *elf.File) *notes {
	n := &notes{variables: map[uint64]variable{}}
	d, err := f.DWARF()
	if err != nil {
		return n
	}
	type entry struct {
		variable
		origin dwarf.Offset
		kind   dwarf.Offset
		addr   uint64
		placed bool
	}
	all := map[dwarf.Offset]*entry{}
	var files []*dwarf.LineFile
	r := d.Reader()
	for {
		e, err := r.Next()
		if err != nil || e == nil {
			break
		}
		switch e.Tag {
		case dwarf.TagCompileUnit:
			files = nil
			lines, err := d.LineReader(e)
			if err != nil || lines == nil {
				continue
			}
			var one dwarf.LineEntry
			for lines.Next(&one) == nil {
				file := ""
				if one.File != nil {
					file = one.File.Name
				}
				n.rows = append(n.rows, row{one.Address, file, one.Line, one.EndSequence})
			}
			files = lines.Files()
		case dwarf.TagVariable:
			v := &entry{}
			if i, ok := e.Val(dwarf.AttrDeclFile).(int64); ok && int(i) < len(files) && files[i] != nil {
				v.file = files[i].Name
			}
			if i, ok := e.Val(dwarf.AttrDeclLine).(int64); ok {
				v.line = int(i)
			}
			if o, ok := e.Val(dwarf.AttrType).(dwarf.Offset); ok {
				v.kind = o
			}
			if o, ok := e.Val(dwarf.AttrSpecification).(dwarf.Offset); ok {
				v.origin = o
			}
			if o, ok := e.Val(dwarf.AttrAbstractOrigin).(dwarf.Offset); ok {
				v.origin = o
			}
			if loc, ok := e.Val(dwarf.AttrLocation).([]byte); ok && len(loc) >= 3 && loc[0] == 0x03 {
				v.addr, v.placed = number(f.ByteOrder, loc[1:]), true
			}
			all[e.Offset] = v
		}
	}
	for _, v := range all {
		if !v.placed {
			continue
		}
		file, line, kind := v.file, v.line, v.kind
		for o, depth := v.origin, 0; o != 0 && depth < 5; depth++ {
			from := all[o]
			if from == nil {
				break
			}
			if file == "" {
				file, line = from.file, from.line
			}
			if kind == 0 {
				kind = from.kind
			}
			o = from.origin
		}
		constant := false
		if kind != 0 {
			if t, err := d.Type(kind); err == nil {
				constant = isConst(t)
			}
		}
		n.variables[v.addr] = variable{file, line, constant}
	}
	sort.SliceStable(n.rows, func(a, b int) bool {
		if n.rows[a].addr != n.rows[b].addr {
			return n.rows[a].addr < n.rows[b].addr
		}
		return n.rows[a].end && !n.rows[b].end
	})
	return n
}

func number(order binary.ByteOrder, b []byte) uint64 {
	switch {
	case len(b) >= 8:
		return order.Uint64(b)
	case len(b) >= 4:
		return uint64(order.Uint32(b))
	}
	return uint64(order.Uint16(b))
}

func isConst(t dwarf.Type) bool {
	for i := 0; i < 20; i++ {
		switch x := t.(type) {
		case *dwarf.QualType:
			if x.Qual == "const" {
				return true
			}
			t = x.Type
		case *dwarf.ArrayType:
			t = x.Type
		case *dwarf.TypedefType:
			t = x.Type
		default:
			return false
		}
	}
	return false
}

// ---- whose is it

var (
	library   = regexp.MustCompile(`(?i)/libraries/([^/]+)/|/libdeps/[^/]+/([^/]+)/`)
	printing  = regexp.MustCompile(`^(?:_*v?s?n?i?f?printf(?:_[rl])?|_*(?:sv?|v)f?i?printf_r|.*_printf_(?:float|i|common).*|_?dtoa(?:_r)?|dtoa_.*|__ftoa_engine|__ultoa_invert|_*(?:fputc|fwrite|strnlen_P|strnlen)|ultoa.*|ltoa.*|_ntoa.*|_vsnprintf.*|vfprintf.*)$`)
	math      = regexp.MustCompile(`^(?:__(?:add|sub|mul|div|cmp|eq|ne|lt|le|gt|ge|unord|fix|fixuns|float|floatuns|extend|trunc|neg|aeabi_[df])[a-z0-9_]*(?:sf|df|hf|si|2f|2d)?[a-z0-9_]*|__fp_.*|(?:sin|cos|tan|asin|acos|atan2?|sqrt|pow|exp|log|log10|floor|ceil|round|fmod|ldexp|modf|scalbn|inverse|square)f?)$`)
	allocator = regexp.MustCompile(`^(?:_*(?:malloc|free|realloc|calloc)(?:_r)?|__brkval|__flp|__malloc_.*|operator (?:new|delete).*)$`)
)

func owner(p Part, raw, project string) string {
	file := strings.ReplaceAll(p.File, "\\", "/")
	lower := strings.ToLower(file)
	if printing.MatchString(p.Name) || printing.MatchString(raw) {
		return "printf"
	}
	if allocator.MatchString(p.Name) {
		return "malloc"
	}
	if math.MatchString(p.Name) || math.MatchString(raw) {
		return "math of the compiler"
	}
	if project != "" && !strings.Contains(lower, "/.pio/") && strings.HasPrefix(lower, strings.ToLower(strings.TrimSuffix(filepath.ToSlash(project), "/"))+"/") {
		return "your sketch"
	}
	if m := library.FindStringSubmatch(file); m != nil {
		return strings.ReplaceAll(m[1]+m[2], "_", " ")
	}
	switch {
	case strings.HasPrefix(p.Name, "String::") || strings.HasPrefix(p.Name, "StringSumHelper::") || strings.HasSuffix(lower, "/wstring.cpp"):
		return "String"
	case strings.Contains(lower, "/cores/") || strings.Contains(lower, "/variants/") || strings.Contains(lower, "/framework-"):
		return coreName(file, p.Name)
	case strings.Contains(lower, "/sketch/") || strings.HasSuffix(lower, ".ino") || strings.HasSuffix(lower, ".ino.cpp"):
		return "your sketch"
	case strings.Contains(lower, "/esp-idf/") || strings.Contains(lower, "/components/") || strings.Contains(lower, "/pico-sdk/") || strings.Contains(lower, "/packages/") || strings.Contains(lower, "/lwip") || strings.Contains(lower, "/tinyusb/"):
		return "SDK of the board"
	case strings.HasPrefix(p.Name, "__vector_") || p.Name == "__vectors":
		return "Arduino core"
	case p.Name == "Serial" || strings.HasPrefix(p.Name, "HardwareSerial::"):
		return "Serial"
	}
	return "not known"
}

func coreName(file, name string) string {
	base := strings.TrimSuffix(path.Base(file), path.Ext(file))
	if strings.HasPrefix(base, "HardwareSerial") || strings.HasPrefix(name, "HardwareSerial::") || strings.HasPrefix(name, "Serial") {
		return "Serial"
	}
	if strings.HasPrefix(base, "USB") || strings.HasPrefix(base, "CDC") || strings.HasPrefix(base, "PluggableUSB") {
		return "USB"
	}
	return "Arduino core"
}
