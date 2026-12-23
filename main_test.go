package main

import (
	"debug/elf"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func TestFindTexts(t *testing.T) {
	got, used := findTexts([]byte("\x01\x02\x00Hello\x00a\x00%d V\r\n\x00\x07x\x00..,,\x00"))
	want := []Text{{"Hello", 6}, {"%d V\r\n", 7}}
	if !reflect.DeepEqual(got, want) || used != 13 {
		t.Errorf("got %q, %d", got, used)
	}
}

func TestFindText(t *testing.T) {
	s := []source{{"a.ino", strings.Split(`// "Hello"
Serial.print(F("Hello"));
Serial.print( F( "Bye" ), "Hello");
x("tab\t");`, "\n")}}
	if spot, ok := findText(s, "Hello"); !ok || spot.Line != 3 {
		t.Error(spot, ok)
	}
	if _, ok := findText(s, "Bye"); ok {
		t.Error("it is in F()")
	}
	if spot, ok := findText(s, "tab\t"); !ok || spot.Line != 4 {
		t.Error(spot, ok)
	}
}

func TestOwner(t *testing.T) {
	for _, c := range [][3]string{
		{"Adafruit_GFX::drawChar", "/home/me/Arduino/libraries/Adafruit_GFX_Library/Adafruit_GFX.cpp", "Adafruit GFX Library"},
		{"begin", `C:\p\.pio\libdeps\uno\FastLED\src\a.cpp`, "FastLED"},
		{"loop", "/tmp/arduino/sketches/ABC/sketch/a.ino.cpp", "your sketch"},
		{"loop", "/home/me/a/a.ino", "your sketch"},
		{"HardwareSerial::write", "/x/cores/arduino/HardwareSerial.cpp", "Serial"},
		{"micros", "/x/cores/arduino/wiring.c", "Arduino core"},
		{"String::concat", "/x/cores/arduino/WString.cpp", "String"},
		{"vfprintf", "", "printf"}, {"__ftoa_engine", "", "printf"}, {"__mulsf3", "", "math of the compiler"}, {"__fp_round", "", "math of the compiler"},
		{"malloc", "", "malloc"}, {"thing", "", "not known"}, {"water", "/home/me/plant/src/water.cpp", "your sketch"}, {"tcp_receive", "/x/packages/esp8266/lwip2/src/tcp_in.c", "SDK of the board"},
	} {
		if got := owner(Part{Name: c[0], File: c[1]}, c[0], "/home/me/plant"); got != c[2] {
			t.Errorf("%s in %s belongs to %q, not %q", c[0], c[1], got, c[2])
		}
	}
}

func TestBig(t *testing.T) {
	if big(1234567) != "1,234,567" || big(12) != "12" {
		t.Error(big(1234567))
	}
}

var forgotten = []struct {
	board, section string
	flash          bool
}{
	{"rp2040", ".data", true}, {"rp2040", ".ota", true}, {"rp2040", ".partition", true},
	// The core of the ESP8266 lists these one by one, but not in the total
	{"esp8266", ".data", true}, {"esp8266", ".rodata", true}, {"esp8266", ".text", true}, {"esp8266", ".text1", true},
	{"esp8266", ".noinit", true}, {"esp8266", ".noinit", false},
}

// The whole way, with programs that arduino-cli built. BUILT names a file with lines: board, sketch, output of arduino-cli.
func TestReal(t *testing.T) {
	list := os.Getenv("BUILT")
	if list == "" {
		t.Skip("BUILT is not set")
	}
	dirs, _ := filepath.Glob(filepath.Join(list, "*"))
	if len(dirs) == 0 {
		t.Fatal("nothing was built")
	}
	flash := regexp.MustCompile(`(?:uses|ICACHE_FLASH_ATTR\), used) (\d+)`)
	ram := regexp.MustCompile(`(?:variables use|RAM \(global, static\), used) (\d+)`)
	for _, dir := range dirs {
		said, err := os.ReadFile(filepath.Join(dir, "said.txt"))
		if err != nil {
			t.Fatal(err)
		}
		elfs, _ := filepath.Glob(filepath.Join(dir, "*.elf"))
		if len(elfs) != 1 {
			t.Fatal(dir, elfs)
		}
		p, err := Read(elfs[0], "")
		if err != nil {
			t.Fatal(err)
		}
		name := filepath.Base(dir)
		number := func(re *regexp.Regexp) uint64 {
			m := re.FindSubmatch(said)
			if m == nil {
				t.Fatalf("%s: arduino-cli said nothing about it: %s", name, said)
			}
			n, _ := strconv.ParseUint(string(m[1]), 10, 64)
			return n
		}
		// Two cores leave out things that do need room. Here they are named, and nothing else may be different
		var moreFlash, moreRAM uint64
		f, err := elf.Open(elfs[0])
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range f.Sections {
			for _, c := range forgotten {
				if strings.HasPrefix(name, c.board) && s.Name == c.section {
					if c.flash {
						moreFlash += s.Size
					} else {
						moreRAM += s.Size
					}
				}
			}
			if s.Flags&elf.SHF_ALLOC != 0 {
				t.Logf("SECTION %s %s %x %d %v", name, s.Name, s.Addr, s.Size, s.Type)
			}
		}
		if want := number(flash) + moreFlash; p.Flash != want {
			t.Errorf("RESULT %s: flash is %d, the Arduino IDE says %d", name, p.Flash, want)
		}
		if ram.Match(said) {
			if want := number(ram) + moreRAM; p.RAM != want {
				t.Errorf("RESULT %s: RAM is %d, the Arduino IDE says %d", name, p.RAM, want)
			}
		}
		var inFlash, r, other uint64
		for _, x := range p.Parts {
			if x.Flash {
				inFlash += x.Size
				if x.Owner == "not known" {
					other += x.Size
				}
			}
			if x.RAM {
				r += x.Size
			}
		}
		if inFlash != p.Flash || r != p.RAM {
			t.Errorf("RESULT %s: the parts are %d and %d, together it is %d and %d", name, inFlash, r, p.Flash, p.RAM)
		}
		t.Logf("RESULT %s: %d flash, %d RAM, owner not known for %d %%", name, p.Flash, p.RAM, other*100/p.Flash)
	}
}
