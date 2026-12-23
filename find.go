package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Build is a finished program and what is known about it.
type Build struct {
	Elf    string
	Sketch string // the folder with the sketch, if it is known
	Board  string // such as arduino:avr:uno
}

type options struct {
	FQBN   string `json:"fqbn"`
	Sketch string `json:"sketchLocation"`
}

// folders where the Arduino IDE and arduino-cli keep what they build
func caches() []string {
	var out []string
	add := func(parts ...string) {
		if parts[0] != "" {
			out = append(out, filepath.Join(parts...))
		}
	}
	add(os.TempDir(), "arduino", "sketches")
	add(os.TempDir()) // arduino-sketch-0123, from older versions
	if dir, err := os.UserCacheDir(); err == nil {
		add(dir, "arduino", "sketches")
	}
	add(os.Getenv("LOCALAPPDATA"), "Temp", "arduino", "sketches")
	return out
}

func newest(files []string) string {
	sort.Slice(files, func(a, b int) bool { return changed(files[a]).After(changed(files[b])) })
	if len(files) == 0 {
		return ""
	}
	return files[0]
}

func changed(file string) time.Time {
	if s, err := os.Stat(file); err == nil {
		return s.ModTime()
	}
	return time.Time{}
}

func readOptions(elf string) options {
	var o options
	if b, err := os.ReadFile(filepath.Join(filepath.Dir(elf), "build.options.json")); err == nil {
		_ = json.Unmarshal(b, &o)
	}
	return o
}

func same(a, b string) bool {
	x, err1 := os.Stat(a)
	y, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(x, y)
}

// Find gets the program for a folder with a sketch, a .ino file or an .elf file.
func Find(what string) (*Build, error) {
	info, err := os.Stat(what)
	if err != nil {
		return nil, fmt.Errorf("there is no %s", what)
	}
	if !info.IsDir() && strings.HasSuffix(strings.ToLower(what), ".elf") {
		o := readOptions(what)
		b := &Build{Elf: what, Sketch: o.Sketch, Board: o.FQBN}
		if b.Sketch == "" {
			b.Sketch = projectOf(what)
		}
		return b, nil
	}
	dir := what
	if !info.IsDir() {
		dir = filepath.Dir(what)
	}
	dir, _ = filepath.Abs(dir)
	// PlatformIO, and "Export compiled binary" of the Arduino IDE
	local, _ := filepath.Glob(filepath.Join(dir, ".pio", "build", "*", "firmware.elf"))
	exported, _ := filepath.Glob(filepath.Join(dir, "build", "*", "*.elf"))
	flat, _ := filepath.Glob(filepath.Join(dir, "build", "*.elf"))
	local = append(append(local, exported...), flat...)
	board := map[string]string{}
	for _, cache := range caches() {
		for _, pattern := range []string{"*", "arduino-sketch-*"} {
			if cache == os.TempDir() && pattern == "*" {
				continue
			}
			found, _ := filepath.Glob(filepath.Join(cache, pattern, "*.elf"))
			for _, elf := range found {
				o := readOptions(elf)
				if o.Sketch != "" && (same(o.Sketch, dir) || same(filepath.Dir(o.Sketch), dir)) {
					local = append(local, elf)
					board[elf] = o.FQBN
				}
			}
		}
	}
	elf := newest(local)
	if elf == "" {
		return nil, fmt.Errorf("%s was not built yet. Press Verify in the Arduino IDE, or give the .elf file", dir)
	}
	b := &Build{Elf: elf, Sketch: dir, Board: board[elf]}
	if b.Board == "" && strings.Contains(elf, "build"+string(filepath.Separator)) {
		b.Board = strings.ReplaceAll(filepath.Base(filepath.Dir(elf)), ".", ":")
	}
	return b, nil
}

func projectOf(elf string) string {
	dir, _ := filepath.Abs(filepath.Dir(elf))
	for i := 0; i < 5; i++ {
		if found, _ := filepath.Glob(filepath.Join(dir, "*.ino")); len(found) > 0 {
			return dir
		}
		if _, err := os.Stat(filepath.Join(dir, "platformio.ini")); err == nil {
			return dir
		}
		dir = filepath.Dir(dir)
	}
	return ""
}

// ---- what the board has

type limits struct{ flash, ram uint64 }

func limitsOf(board string) limits {
	b := strings.ToLower(board)
	has := func(names ...string) bool {
		for _, n := range names {
			if strings.Contains(b, n) {
				return true
			}
		}
		return false
	}
	switch {
	case has("atmega168"):
		return limits{14336, 1024}
	case has("megaadk", "atmega2560", ":mega", "megaatmega2560"):
		return limits{253952, 8192}
	case has("avr:uno", "avr:mini", "avr:pro", "avr:nano", "avr:ethernet", "avr:fio", "avr:diecimila", "avr:bt") || b == "uno":
		if has("nano", "mini", "pro", "diecimila", "fio", "bt") && !has("cpu=atmega328old") {
			return limits{30720, 2048}
		}
		if has("cpu=atmega328old") {
			return limits{30720, 2048}
		}
		return limits{32256, 2048}
	case has("leonardo", "micro", "esplora", "yun", "lilypadusb", "32u4"):
		return limits{28672, 2560}
	}
	return limits{}
}

// ---- where a text stands in the sketch

// Spot is a line in the sketch.
type Spot struct {
	File string
	Line int
}

type source struct {
	name  string
	lines []string
}

func readSketch(dir string) []source {
	var out []source
	if dir == "" {
		return nil
	}
	_ = filepath.Walk(dir, func(file string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		if info.IsDir() {
			n := info.Name()
			if file != dir && (strings.HasPrefix(n, ".") || n == "build" || n == "libraries" || n == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		switch strings.ToLower(filepath.Ext(file)) {
		case ".ino", ".pde", ".cpp", ".cc", ".c", ".h", ".hpp":
			if b, err := os.ReadFile(file); err == nil && len(b) < 4<<20 {
				rel, _ := filepath.Rel(dir, file)
				out = append(out, source{filepath.ToSlash(rel), strings.Split(string(b), "\n")})
			}
		}
		return nil
	})
	return out
}

var escapes = strings.NewReplacer("\\", "\\\\", "\"", "\\\"", "\n", "\\n", "\r", "\\r", "\t", "\\t")

// Println puts F( in front, or PSTR(. Then the text is not the one in the RAM.
var wrapped = regexp.MustCompile(`(?:\bF|\bPSTR|\bFPSTR|\bPROGMEM\b.*)\s*\(?\s*$`)

func findText(sources []source, text string) (Spot, bool) {
	quoted := "\"" + escapes.Replace(text) + "\""
	for _, s := range sources {
		for i, line := range s.lines {
			from := 0
			for {
				at := strings.Index(line[from:], quoted)
				if at < 0 {
					break
				}
				before := line[:from+at]
				if !wrapped.MatchString(before) && !strings.Contains(before, "//") {
					return Spot{s.name, i + 1}, true
				}
				from += at + len(quoted)
			}
		}
	}
	return Spot{}, false
}
