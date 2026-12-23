// flashhog shows what fills the flash and the RAM of an Arduino sketch.
package main

import (
	"debug/elf"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const version = "0.1.0"

const usage = `flashhog: what fills the flash and the RAM of your Arduino sketch

  flashhog                 the sketch in this folder, after you built it
  flashhog MySketch        the sketch in another folder
  flashhog firmware.elf    a finished program

  --all       show every function and variable
  --version

It works with the Arduino IDE, arduino-cli and PlatformIO, and changes nothing.
`

func main() {
	all := false
	what := ""
	for _, a := range os.Args[1:] {
		switch {
		case a == "--all":
			all = true
		case a == "--version":
			fmt.Println("flashhog " + version)
			return
		case a == "-h" || a == "--help":
			fmt.Print(usage)
			return
		case strings.HasPrefix(a, "-") || what != "":
			fmt.Fprint(os.Stderr, usage)
			os.Exit(2)
		default:
			what = a
		}
	}
	if what == "" {
		what = "."
	}
	build, err := Find(what)
	if err == nil {
		var p *Program
		if p, err = Read(build.Elf, build.Sketch); err == nil {
			info, _ := os.Stdout.Stat()
			colour := (info != nil && info.Mode()&os.ModeCharDevice != 0 || os.Getenv("CLICOLOR_FORCE") != "") && os.Getenv("NO_COLOR") == ""
			fmt.Print(Report(p, build, readSketch(build.Sketch), all, colour))
			return
		}
	}
	fmt.Fprintln(os.Stderr, "flashhog:", err)
	os.Exit(2)
}

type group struct {
	name  string
	size  uint64
	parts []Part
}

func groups(parts []Part, use func(Part) bool) []group {
	by := map[string]*group{}
	for _, p := range parts {
		if !use(p) {
			continue
		}
		g := by[p.Owner]
		if g == nil {
			g = &group{name: p.Owner}
			by[p.Owner] = g
		}
		g.size += p.Size
		g.parts = append(g.parts, p)
	}
	var out []group
	for _, g := range by {
		sort.SliceStable(g.parts, func(a, b int) bool { return g.parts[a].Size > g.parts[b].Size })
		out = append(out, *g)
	}
	sort.Slice(out, func(a, b int) bool {
		if out[a].size != out[b].size {
			return out[a].size > out[b].size
		}
		return out[a].name < out[b].name
	})
	return out
}

// 12345 becomes 12,345
func big(n uint64) string {
	s := fmt.Sprint(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func short(name string, most int) string {
	r := []rune(name)
	if len(r) > most {
		return string(r[:most-1]) + "…"
	}
	return name
}

// Report writes the whole answer.
func Report(p *Program, b *Build, sources []source, all, colour bool) string {
	var out strings.Builder
	paint := func(code, text string) string {
		if !colour {
			return text
		}
		return "\x1b[" + code + "m" + text + "\x1b[0m"
	}
	name := filepath.Base(b.Sketch)
	if b.Sketch == "" || name == "." {
		name = filepath.Base(b.Elf)
	}
	fmt.Fprintf(&out, "\n%s", paint("1", name))
	if b.Board != "" {
		fmt.Fprintf(&out, "  %s", paint("2", b.Board))
	}
	out.WriteString("\n\n")
	limit := limitsOf(b.Board)
	total := func(label string, used, most uint64) {
		if most == 0 {
			fmt.Fprintf(&out, "%-6s %9s bytes\n", label, big(used))
			return
		}
		percent := used * 100 / most
		code := "32"
		if percent >= 90 {
			code = "31"
		} else if percent >= 75 {
			code = "33"
		}
		full := int(percent * 30 / 100)
		if full > 30 {
			full = 30
		}
		fmt.Fprintf(&out, "%-6s %9s of %7s bytes  %s%s %s\n", label, big(used), big(most), paint(code, strings.Repeat("█", full)), paint("2", strings.Repeat("░", 30-full)), paint(code, fmt.Sprintf("%d %%", percent)))
	}
	total("Flash", p.Flash, limit.flash)
	total("RAM", p.RAM, limit.ram)

	table := func(label string, use func(Part) bool, whole uint64) {
		fmt.Fprintf(&out, "\n%s\n", paint("1", label))
		list := groups(p.Parts, use)
		shown := 0
		var rest uint64
		for _, g := range list {
			if !all && g.name != "your sketch" && (shown >= 8 || g.size*100 < whole) {
				rest += g.size
				continue
			}
			shown++
			biggest := ""
			if !all && len(g.parts) > 0 && g.name != "texts in quotes" && g.name != "start-up and tables" {
				top := g.parts[0]
				biggest = fmt.Sprintf("most of it: %s %s", short(top.Name, 40), big(top.Size))
				if len(g.parts) == 1 {
					biggest = short(top.Name, 50)
				} else if top.Size*4 < g.size {
					biggest = fmt.Sprintf("%d parts, the largest is %s with %s", len(g.parts), short(top.Name, 34), big(top.Size))
				}
			}
			fmt.Fprintf(&out, "%9s  %-24s %s\n", big(g.size), short(g.name, 24), paint("2", biggest))
			if all {
				for _, one := range g.parts {
					at := ""
					if one.File != "" {
						at = fmt.Sprintf("%s:%d", filepath.Base(filepath.ToSlash(one.File)), one.Line)
					}
					fmt.Fprintf(&out, "%s\n", paint("2", fmt.Sprintf("%20s  %-50s %s", big(one.Size), short(one.Name, 50), at)))
				}
			}
		}
		if rest > 0 {
			fmt.Fprintf(&out, "%9s  %s\n", big(rest), "the rest")
		}
	}
	table("Flash", func(x Part) bool { return x.Flash }, p.Flash)
	table("RAM", func(x Part) bool { return x.RAM }, p.RAM)

	if tips := Tips(p, sources); len(tips) > 0 {
		fmt.Fprintf(&out, "\n%s\n", paint("1", "What you can save"))
		for _, t := range tips {
			fmt.Fprintf(&out, "%s  %s\n", paint("32", fmt.Sprintf("%9s", big(t.Size))), t.Text)
			for i, line := range t.Lines {
				if i == 6 && !all {
					fmt.Fprintf(&out, "           %s\n", paint("2", fmt.Sprintf("and %d more, see --all", len(t.Lines)-6)))
					break
				}
				fmt.Fprintf(&out, "           %s\n", paint("2", line))
			}
		}
	}
	out.WriteString("\n")
	return out.String()
}

// Tip is one thing that would make the program smaller.
type Tip struct {
	Size  uint64
	Text  string
	Lines []string
}

// Tips looks for what people often do not know.
func Tips(p *Program, sources []source) []Tip {
	var tips []Tip
	avr := p.Machine == elf.EM_AVR
	if len(p.Texts) > 0 {
		var mine Tip
		for _, t := range p.Texts {
			if spot, ok := findText(sources, t.Value); ok {
				mine.Size += uint64(t.Size)
				mine.Lines = append(mine.Lines, fmt.Sprintf("%4d  %s:%d  \"%s\"", t.Size, spot.File, spot.Line, short(escapes.Replace(t.Value), 44)))
			}
		}
		if len(mine.Lines) > 0 {
			sort.SliceStable(mine.Lines, func(a, b int) bool { return mine.Lines[a][:4] > mine.Lines[b][:4] })
			mine.Text = "bytes of RAM: these texts are copied into the RAM. Print them with F(\"...\")"
			tips = append(tips, mine)
		}
	}
	if avr {
		var tip Tip
		for _, x := range p.Parts {
			if x.RAM && x.Flash && x.Const && x.Size >= 16 && !strings.HasPrefix(x.Name, "vtable") {
				tip.Size += x.Size
				tip.Lines = append(tip.Lines, fmt.Sprintf("%4d  %s  %s:%d", x.Size, x.Name, filepath.Base(filepath.ToSlash(x.File)), x.Line))
			}
		}
		if len(tip.Lines) > 0 {
			tip.Text = "bytes of RAM: these never change, but are in the RAM. PROGMEM keeps them in the flash, and pgm_read_byte reads them"
			tips = append(tips, tip)
		}
	}
	sum := func(use func(Part) bool) (n uint64) {
		for _, x := range p.Parts {
			if x.Flash && use(x) {
				n += x.Size
			}
		}
		return
	}
	if avr {
		if n := sum(func(x Part) bool { return x.Owner == "printf" }); n > 1000 {
			tips = append(tips, Tip{Size: n, Text: "bytes of flash: printf and its helpers. Several Serial.print() are often smaller"})
		}
		if n := sum(func(x Part) bool { return x.Owner == "math of the compiler" }); n > 700 {
			tips = append(tips, Tip{Size: n, Text: "bytes of flash: calculating with float. Whole numbers, such as millivolts instead of volts, need no extra code"})
		}
		if n := sum(func(x Part) bool { return x.Owner == "String" || x.Owner == "malloc" }); n > 700 {
			tips = append(tips, Tip{Size: n, Text: "bytes of flash: String and the memory it asks for. A char array needs neither, and does not tear the RAM into pieces"})
		}
	}
	return tips
}
