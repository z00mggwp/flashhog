# Contributing

A report about a wrong number helps most with the board, the sketch, and the last lines that the Arduino IDE wrote.

- `program.go` takes the finished program apart and decides whose each part is
- `find.go` finds the program, the limits of the board, and texts in the sketch
- `main.go` writes the report and the tips

`go test ./...` runs the quick tests. The workflow in `.github/workflows/ci.yml` builds sketches for real boards with arduino-cli and compares the totals. A new board needs one line there, and often a rule in `where` in `program.go`.
