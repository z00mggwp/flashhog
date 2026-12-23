> **Note:** This project is no longer actively developed. The code and releases stay available.

# flashhog

"Sketch uses 31984 bytes (99%) of program storage space." And who used them?

flashhog shows what fills the flash and the RAM of your Arduino sketch: which library, which function, which text. Then it tells you what you can save, with the line in your sketch.

![flashhog in a terminal](docs/flashhog.png)

With [Scoop](https://scoop.sh):

```
scoop bucket add z00 https://github.com/z00mggwp/scoop-bucket
scoop install z00/flashhog
```

## Use it

Take the file for your system from the [releases](https://github.com/z00mggwp/flashhog/releases), or with Go:

```sh
go install github.com/z00mggwp/flashhog@latest
```

Build your sketch as always. Then run flashhog in its folder:

```sh
cd MySketch
flashhog
```

It finds what the Arduino IDE 2, arduino-cli or PlatformIO built. You can also give it the finished program: `flashhog firmware.elf`. It needs no board and changes nothing.

`flashhog --all` lists every function and variable.

## What it tells you

- **Texts in the RAM.** On an Uno, `Serial.println("Hello")` keeps the text in the RAM all the time. `F("Hello")` does not. flashhog lists the texts that are really there, with their lines.
- **Tables that never change**, but are in the RAM, because `PROGMEM` is missing.
- **printf, float, String.** What each of them costs in your sketch, not in general.
- **Whose code it is.** The compiler puts small functions into the ones that call them. In the example of the Adafruit SSD1306 library, `main` seems to be 6,872 bytes, but nearly all of it belongs to libraries. flashhog reads the notes of the compiler and gives every piece to whoever wrote it.

## Can I trust the numbers?

On every change, sketches are built for the boards below, and the totals have to be the same as those of the Arduino tools, to the byte:

| Board | Flash | RAM |
| --- | --- | --- |
| Uno, Mega, Leonardo | the same | the same |
| ESP32, ESP32-C3 | the same | the same |
| MKR Zero (SAMD) | the same | the same |
| Pico (core of Earle Philhower) | the IDE leaves out the start values of variables and the loader for updates, flashhog counts them | the same |
| ESP8266 | the IDE counts only the code in the flash, flashhog also what is copied from there into the RAM | the IDE leaves out `.noinit`, 56 bytes |

All parts together have to give the total as well.

Some libraries come without notes about who wrote what, such as the C library of the compiler and the Wi-Fi of the ESP8266. They are listed as "not known". The savings are an upper limit: if another library needs `printf` too, it stays.

## License

MIT
