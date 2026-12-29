package term

import (
	"strings"
	"testing"
)

const kittyTile = "\U0010eeee"
const kittyVirtual42 = "\x1b_Ga=T,U=1,i=42,p=7,f=24,s=1,v=1,c=80,r=4;/wAA\x1b\\"

func kittyStrips(screen *Terminal, y int) (got []KittySpan) {
	screen.KittySpans(screen.Row(y), func(s KittySpan) { got = append(got, s) })
	return
}

func TestKittyVirtualPutAndWideGrid(t *testing.T) {
	screen := New(100, 4, 10)
	feed(screen, "\x1b[?1049hjpg")
	before := screen.Cursor()
	// A remote picker transmits first, creates the prototype at the search
	// prompt, then paints the preview in another pane, often before decode.
	stream := "\x1b_Ga=t,i=66051,f=24,s=1,v=1;/wAA\x1b\\\x1b_Ga=p,U=1,i=66051,p=7,c=80,r=3\x1b\\"
	for _, b := range []byte(stream) {
		screen.Write([]byte{b})
	}
	if screen.Cursor() != before {
		t.Fatal("virtual put moved the cursor")
	}
	grid := "\x1b[3;11H\x1b[38;2;1;2;3;58:2::0:0:7m"
	for x := range 80 {
		grid += kittyTile + "\u030d" + string(kittyDiacritics[x])
	}
	for _, b := range []byte(grid) {
		screen.Write([]byte{b})
	}
	feed(screen, "\x1b[1;1H\x1b[2K")
	screen.WaitImages()
	if got := screen.Images(); len(got) != 1 || !got[0].Virtual || got[0].LineID != 0 {
		t.Fatalf("prototype anchored at prompt: %+v", got)
	}
	got := kittyStrips(screen, 2)
	if len(got) != 1 || got[0].Column != 10 || got[0].Width != 80 || got[0].Y != 1 || got[0].X != 0 || got[0].Placement.ProtocolID != 7 {
		t.Fatalf("wide preview = %+v", got)
	}
	feed(screen, "\x1b[3;41Htext")
	got = kittyStrips(screen, 2)
	if len(got) != 2 || got[0].Width != 30 || got[1].Column != 44 || got[1].X != 34 || got[1].Width != 46 {
		t.Fatalf("overwritten strip = %+v", got)
	}
	feed(screen, "\x1b[2J")
	if len(kittyStrips(screen, 2)) != 0 {
		t.Fatal("erased preview still visible")
	}
}

func TestKittyVirtualInheritanceAndIdentity(t *testing.T) {
	screen := New(16, 4, 10)
	feed(screen, "\x1b_Ga=T,U=1,i=2147483690,f=24,s=1,v=1,p=7,c=5,r=2,m=1;/wAA\x1b\\\x1b_Gm=0;AAAA\x1b\\")
	screen.WaitImages()
	if screen.findKittyImage(2147483690) != nil {
		t.Fatal("bad payload retained")
	}
	// High byte 128; successive cells omit one, two and three diacritics.
	feed(screen, "\x1b_Ga=T,U=1,i=2147483690,f=24,s=2,v=1,p=7,c=5,r=2,m=1;/wAA\x1b\\\x1b_Gm=0;AAAA\x1b\\")
	if c := screen.Cursor(); c.X != 0 || c.Y != 0 {
		t.Fatalf("virtual transmit moved cursor: %+v", c)
	}
	feed(screen, "\x1b[38;5;42;58;5;7m"+kittyTile+"\u030d\u0305\u082d"+kittyTile+"\u030d\u030d"+kittyTile+"\u030d"+kittyTile+"\x1b[58;5;8m"+kittyTile+"\u030d\u0305\u082d")
	screen.WaitImages()
	got := kittyStrips(screen, 0)
	if len(got) != 1 || got[0].Width != 4 || got[0].Y != 1 {
		t.Fatalf("inherited strip = %+v", got)
	}
	feed(screen, "\x1b[59m"+kittyTile+"\u0305\u0305\u082d")
	if got := kittyStrips(screen, 0); len(got) != 2 || got[1].Column != 5 {
		t.Fatalf("default placement = %+v", got)
	}
}

func TestKittyVirtualDeleteAndReplace(t *testing.T) {
	screen := New(20, 4, 0)
	feed(screen, kittyVirtual42+"\x1b[38;5;42;58;5;7m"+strings.Repeat(kittyTile, 4))
	screen.WaitImages()
	if got := kittyStrips(screen, 0); len(got) != 1 || got[0].Width != 4 {
		t.Fatalf("initial grid = %+v", got)
	}
	feed(screen, "\x1b_Ga=p,i=42,p=7,U=1,c=2,r=1\x1b\\\x1b_Ga=p,i=42,p=8,c=2,r=1\x1b\\")
	screen.WaitImages()
	if got := kittyStrips(screen, 0); len(got) != 1 || got[0].Width != 2 || len(screen.Images()) != 2 {
		t.Fatalf("replacement = %+v", got)
	}
	for _, op := range []string{"p,p=7", "P,p=8", "a", "A", "I,i=42,p=8"} {
		feed(screen, "\x1b_Ga=d,d="+op+"\x1b\\")
		screen.WaitImages()
		if got := kittyStrips(screen, 0); len(got) != 1 || got[0].Width != 2 {
			t.Fatalf("%s dropped prototype: %+v", op, got)
		}
	}
	feed(screen, "\x1b_Ga=d,d=I,i=42,p=7\x1b\\")
	screen.WaitImages()
	if len(kittyStrips(screen, 0)) != 0 || screen.findKittyImage(42) != nil {
		t.Fatal("deleted prototype retained")
	}
}

func TestKittyVirtualCellEditsAndHistory(t *testing.T) {
	screen := New(10, 3, 10)
	feed(screen, kittyVirtual42+"\x1b[38;5;42;58;5;7m"+kittyTile+"\u030d\u030e\r\x1b[2@\x1b[P")
	screen.WaitImages()
	check := func() {
		t.Helper()
		got := kittyStrips(screen, 0)
		if len(got) != 1 || got[0].Column != 1 || got[0].X != 2 || got[0].Y != 1 {
			t.Fatalf("moved grid = %+v", got)
		}
		checkInvariants(t, screen)
	}
	check()
	feed(screen, "\r\nx\r\ny\r\nz")
	screen.Scroll(1)
	check()
	screen.Resize(8, 3)
	screen.Scroll(10)
	check()
}

func BenchmarkKittyPlaceholderGrid(b *testing.B) {
	screen := New(100, 4, 10)
	feed(screen, kittyVirtual42+"\x1b[38;5;42m"+strings.Repeat(kittyTile, 80))
	screen.WaitImages()
	count := 0
	draw := func(s KittySpan) { count += s.Width }
	screen.KittySpans(screen.Row(0), draw)
	b.ReportAllocs()
	for b.Loop() {
		screen.KittySpans(screen.Row(0), draw)
	}
	if count != (b.N+1)*80 {
		b.Fatal(count)
	}
}
