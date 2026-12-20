package rdp

import (
	"io"
	"testing"

	"motty/internal/rdpcore/protocol/mcs"
)

func TestDriveStaticChannels(t *testing.T) {
	for _, audio := range []bool{false, true} {
		opts := DefaultOptions()
		if audio {
			opts.Sound = func(uint32, uint16) (io.WriteCloser, error) {
				t.Fatal("opening a sound device during negotiation")
				return nil, nil
			}
		}
		for _, shared := range []bool{false, true} {
			if shared {
				opts.Drives = []DriveRedirect{{Name: "001_syncthing", LocalPath: t.TempDir()}}
			}
			defs := staticChannels(opts)
			seen := map[string]bool{}
			for _, ch := range defs {
				if seen[ch.Name] {
					t.Fatalf("duplicate %s", ch.Name)
				}
				seen[ch.Name] = true
				if ch.Name == "rdpdr" && ch.Options&mcs.ChannelOptionShowProtocol != 0 {
					t.Fatal("Windows would see a channel header before the device reply")
				}
			}
			if seen["rdpdr"] != (shared || audio) || seen["rdpsnd"] != (shared || audio) || defs[len(defs)-1].Name != "drdynvc" || (opts.Sound != nil) != audio {
				t.Fatalf("drives=%v audio=%v: %+v", shared, audio, defs)
			}
		}
	}
}
