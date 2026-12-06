package agent

import (
	"context"
	"testing"

	"motty/internal/ai/gate"
	"motty/internal/ai/llm"
	"motty/internal/ai/risk"
	"motty/internal/ai/tools"
)

// screenBackend is a backend with a remote desktop whose every screenshot is
// a new picture.
type screenBackend struct {
	*fakeBackend
	shots int
}

func (b *screenBackend) DesktopScreenshot(_ context.Context, args tools.DesktopScreenshotArgs) (gate.DesktopCapture, error) {
	b.shots++
	return gate.DesktopCapture{Image: gate.Image{MediaType: llm.ImageJPEG, Data: []byte{0xff, 0xd8, 0xff, byte(b.shots)}},
		Protocol: "VNC", Width: 800, Height: 600, ImageWidth: 800, ImageHeight: 600, Region: args.Region}, nil
}

func (b *screenBackend) DesktopAct(context.Context, tools.DesktopActArgs) (gate.DesktopActResult, error) {
	return gate.DesktopActResult{}, nil
}

// TestOnlyTheNewestScreensGoToTheModel: a long task on a desktop sends the
// pictures of its last few screenshots, not every one it took, and what the run
// leaves in the history keeps none.
func TestOnlyTheNewestScreensGoToTheModel(t *testing.T) {
	shot := func(id string) turn {
		return turn{events: []llm.Event{call(id, tools.NameDesktopScreenshot, `{}`), done(1, 1)}}
	}
	p := &fakeProvider{turns: []turn{shot("a"), shot("b"), shot("c"), {events: []llm.Event{text("done"), done(1, 1)}}}}
	backend := &screenBackend{fakeBackend: &fakeBackend{}}
	cfg := Config{Provider: p, Model: "m", Mode: ModeAgent,
		Gate: gate.Gate{Backend: backend, Policy: risk.Policy{Enabled: true}, Mode: gate.ModeAllowAll}}
	messages, err := Run(context.Background(), cfg, nil, "look", nil)
	if err != nil {
		t.Fatal(err)
	}
	pictures := func(messages []llm.Message) (count int, newest byte) {
		for _, message := range messages {
			for _, image := range message.Images {
				count++
				newest = image.Data[len(image.Data)-1]
			}
		}
		return count, newest
	}
	last := p.reqs[len(p.reqs)-1]
	if count, newest := pictures(last.Messages); count != maxToolImages || newest != 3 {
		t.Fatalf("the last request carried %d pictures, the newest #%d; want the %d newest", count, newest, maxToolImages)
	}
	if count, _ := pictures(messages); count != 0 {
		t.Fatalf("the history kept %d pictures", count)
	}
}
