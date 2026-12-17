package term

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
)

func itermPNG(t testing.TB, width, height int) []byte {
	t.Helper()
	picture := image.NewNRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		picture.SetNRGBA(0, y, color.NRGBA{R: 255, A: 255})
		picture.SetNRGBA(width-1, y, color.NRGBA{G: 255, A: 255})
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, picture); err != nil {
		t.Fatal(err)
	}
	return encoded.Bytes()
}

// An auto-sized File= image reserves its place before the pixels decode, so
// the reserved placement must already carry the source size the image header
// names: otherwise the terminal treats it as one row tall and text written over
// its lower rows does not clear it.
func TestITermImageRecordsSourceSizeBeforeDecode(t *testing.T) {
	terminal := newTerm(20, 6)
	terminal.SetCellPixels(10, 20)
	encoded := base64.StdEncoding.EncodeToString(itermPNG(t, 20, 40))
	feed(terminal, "\x1b]1337;File=inline=1:"+encoded+"\x07")
	placements := terminal.Images()
	if len(placements) != 1 || placements[0].Image != nil {
		t.Fatalf("placements = %+v", placements)
	}
	if placements[0].SourceWidth != 20 || placements[0].SourceHeight != 40 {
		t.Fatalf("source = %dx%d before decode, want 20x40", placements[0].SourceWidth, placements[0].SourceHeight)
	}
	if rows := terminal.imageSpanRows(placements[0]); rows != 2 {
		t.Fatalf("reserved span = %d rows, want 2", rows)
	}
	// Two rows tall (40px / 20px per row): the cursor stops on the second row,
	// where imgcat's newline then puts the shell prompt below the picture.
	expectCursor(t, terminal, 0, 1)
	terminal.WaitImages()
}

// Moving the cursor past an image must not go through a control character:
// with newline mode set a line feed resets the column, while the image's own
// cursor placement leaves the column where the program put it.
func TestITermImageCursorMoveKeepsColumnUnderNewlineMode(t *testing.T) {
	terminal := newTerm(20, 6)
	terminal.SetCellPixels(10, 20)
	feed(terminal, "\x1b[20habc")
	encoded := base64.StdEncoding.EncodeToString(itermPNG(t, 2, 1))
	feed(terminal, "\x1b]1337;File=inline=1;width=2;height=3:"+encoded+"\x07")
	expectCursor(t, terminal, 3, 2)
	terminal.WaitImages()
	if placements := terminal.Images(); len(placements) != 1 || placements[0].Image == nil {
		t.Fatalf("placements = %+v", placements)
	}
}

// imgcat sends a newer multipart transfer: the metadata, base64 chunks and an
// end marker, each as its own OSC sequence. The reassembled image is placed
// like a single File= sequence, even when the bytes split across reads.
func TestITermMultipartImageReassemblesAcrossSplitInput(t *testing.T) {
	encoded := base64.StdEncoding.EncodeToString(itermPNG(t, 20, 40))
	var transfer strings.Builder
	transfer.WriteString("\x1b]1337;MultipartFile=inline=1;width=2;height=3\x07")
	for offset := 0; offset < len(encoded); offset += 40 {
		part := encoded[offset:min(offset+40, len(encoded))]
		if (offset/40)%2 == 0 {
			transfer.WriteString("\x1b]1337;FilePart=" + part + "\x07")
		} else {
			transfer.WriteString("\x1b]1337;FilePart=" + part + "\x1b\\")
		}
	}
	transfer.WriteString("\x1b]1337;FileEnd\x1b\\")

	terminal := newTerm(20, 6)
	terminal.SetCellPixels(10, 20)
	data := transfer.String()
	for index := range data {
		feed(terminal, data[index:index+1])
	}
	terminal.WaitImages()
	placements := terminal.Images()
	if len(placements) != 1 || placements[0].Image == nil {
		t.Fatalf("placements = %+v", placements)
	}
	if placements[0].Image.Width != 20 || placements[0].Image.Height != 40 {
		t.Fatalf("image = %dx%d, want 20x40", placements[0].Image.Width, placements[0].Image.Height)
	}
	expectCursor(t, terminal, 0, 2)
}

// CAN cancels the sequence in progress, including a multipart image whose
// earlier parts have already arrived; a later end marker must not place the
// abandoned bytes. Stray parts and end markers are ignored.
func TestITermMultipartImageAbortDiscardsParts(t *testing.T) {
	encoded := base64.StdEncoding.EncodeToString(itermPNG(t, 20, 40))
	terminal := newTerm(20, 6)
	terminal.SetCellPixels(10, 20)
	feed(terminal, "\x1b]1337;MultipartFile=inline=1;width=2;height=3\x07")
	feed(terminal, "\x1b]1337;FilePart="+encoded[:max(1, len(encoded)/2)]+"\x07\x18")
	feed(terminal, "\x1b]1337;FileEnd\x1b\\")
	feed(terminal, "\x1b]1337;FilePart="+encoded[:len(encoded)/2]+"\x07\x1b]1337;FileEnd\x07")
	terminal.WaitImages()
	if got := terminal.Images(); len(got) != 0 {
		t.Fatalf("an aborted or stray multipart transfer left an image: %+v", got)
	}
}
