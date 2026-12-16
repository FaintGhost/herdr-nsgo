package hc

import (
	"bufio"
	"compress/flate"
	"encoding/base64"
	"io"
	"log"
	"sync"
)

// The far side compresses what `hc connect` writes before it crosses the network, when it can: Go's
// SSH has no compression, and a chat's transcript, a terminal's history and the session list are
// text that shrinks to a fifth or less. Requests stay plain, as they are small.
//
// A short Python program does it, as Python is what the app already uses on the far side to find
// transcripts. It writes linkCompressMagic and then a raw deflate stream, flushed after every read
// so nothing waits for more output. Where Python is missing or cannot start, `hc connect` runs as it
// always did, and the app reads it plain.
const linkCompressMagic = "HZ1\n"

// linkCompressorExit is the code the program exits with when it could not start hc, before it
// wrote anything, so the shell can run hc itself.
const linkCompressorExit = 97

const linkCompressorPy = `import os, sys
try:
    import zlib, subprocess
    p = subprocess.Popen(sys.argv[1:], stdout=subprocess.PIPE, bufsize=0)
except Exception:
    sys.exit(97)
out = sys.stdout.buffer
z = zlib.compressobj(6, zlib.DEFLATED, -15)
fd = p.stdout.fileno()
try:
    out.write(b"HZ1\n")
    out.flush()
    while True:
        b = os.read(fd, 65536)
        if not b:
            break
        out.write(z.compress(b) + z.flush(zlib.Z_SYNC_FLUSH))
        out.flush()
    out.write(z.flush())
    out.flush()
except Exception:
    p.kill()
sys.exit(p.wait())
`

// linkCompressorShell runs hc ("$p") through the compressor, and falls back to running it plain
// when Python is not there or could not start it. On a Mac, /usr/bin/python3 without the command
// line tools only asks to install them in a window on that Mac, so it is left alone there.
func linkCompressorShell() string {
	code := base64.StdEncoding.EncodeToString([]byte(linkCompressorPy))
	return `if command -v python3 >/dev/null 2>&1 && { [ "$(uname)" != Darwin ] || [ "$(command -v python3)" != /usr/bin/python3 ] || xcode-select -p >/dev/null 2>&1; }; then ` +
		`python3 -c "import base64;exec(base64.b64decode(\"` + code + `\"))" "$p" connect; s=$?; [ $s = 97 ] || exit $s; fi; `
}

// linkReader reads what hc wrote, unpacking it when the far side compressed it.
type linkReader struct {
	src  *bufio.Reader
	once sync.Once
	r    io.Reader
}

// NewLinkReader reads what hc wrote on r, unpacking it when the far side compressed it.
func NewLinkReader(r io.Reader) io.Reader {
	return &linkReader{src: bufio.NewReaderSize(r, 64<<10)}
}

func (l *linkReader) Read(p []byte) (int, error) {
	l.once.Do(func() {
		l.r = l.src
		if head, err := l.src.Peek(len(linkCompressMagic)); err == nil && string(head) == linkCompressMagic {
			_, _ = l.src.Discard(len(linkCompressMagic))
			l.r = flate.NewReader(l.src)
			log.Printf("hc link: compressed")
		}
	})
	return l.r.Read(p)
}
