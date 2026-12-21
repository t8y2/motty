package workbench

import (
	"math"
	"time"

	"github.com/vivaui/viva/gfx"
)

const (
	aiSliderPoolSize       = 24
	aiSliderParticleCount  = 16
	aiSliderTrackHeight    = float32(24)
	aiSliderThumbDiameter  = float32(28)
	aiSliderHeight         = float32(32)
	aiSliderGlowScale      = float32(2.6)
	aiSliderDotDiameter    = float32(4.2)
	aiSliderMaxDelta       = 50 * time.Millisecond
	aiSliderSettleEpsilon  = float32(0.0008)
	aiSliderVisibleEpsilon = float32(0.015)
)

type aiSliderParticle struct {
	u           float32
	v           float32
	vx          float32
	vy          float32
	baseRadius  float32
	phase       float32
	twinkleFreq float32
	age         float32
	life        float32
	isSparkle   bool
}

// aiReasoningSliderState retains the animated progress, drag grab state, and
// fixed-size particle pool for the AI reasoning effort capsule slider without
// allocating on the paint path.
type aiReasoningSliderState struct {
	particles      [aiSliderPoolSize]aiSliderParticle
	rng            uint32
	seeded         bool
	initialized    bool
	visualProgress float32
	lastIndex      int
	burstEnergy    float32
	lastNow        time.Duration
	dragging       bool
	grab           float32
}

func (s *aiReasoningSliderState) Burst() {
	if s != nil {
		s.burstEnergy = 1.1
	}
}

func (s *aiReasoningSliderState) Dragging() bool {
	return s != nil && s.dragging
}

func (s *aiReasoningSliderState) Reset() {
	if s == nil {
		return
	}
	s.initialized = false
	s.lastNow = 0
	s.burstEnergy = 0
	s.dragging = false
	s.grab = 0
}

func (s *aiReasoningSliderState) nextFloat() float32 {
	if s.rng == 0 {
		s.rng = 0x6d2b79f5
	}
	x := s.rng
	x ^= x << 13
	x ^= x >> 17
	x ^= x << 5
	s.rng = x
	return float32(x&0x00ffffff) / float32(0x01000000)
}

func (s *aiReasoningSliderState) makeParticle(initial bool) aiSliderParticle {
	layer := s.nextFloat()
	u := s.nextFloat() * 0.25
	if initial {
		u = s.nextFloat()
	}
	baseR := 1.15 + s.nextFloat()*1.05
	if layer > 0.65 {
		baseR = 0.85 + s.nextFloat()*0.70
	}
	life := 2.2 + s.nextFloat()*3.0
	age := float32(0)
	if initial {
		age = s.nextFloat() * life
	}
	return aiSliderParticle{
		u:           u,
		v:           (s.nextFloat()*2 - 1) * 0.72,
		vx:          0.04 + s.nextFloat()*0.095,
		vy:          (s.nextFloat() - 0.5) * 0.14,
		baseRadius:  baseR,
		phase:       s.nextFloat() * 2 * math.Pi,
		twinkleFreq: 1.4 + s.nextFloat()*2.6,
		age:         age,
		life:        life,
		isSparkle:   layer > 0.78,
	}
}

func (s *aiReasoningSliderState) ensureSeeded() {
	if s.seeded {
		return
	}
	s.seeded = true
	for i := range s.particles {
		s.particles[i] = s.makeParticle(true)
	}
}

func aiSliderTrackBounds(bounds gfx.Rect) gfx.Rect {
	const padX = float32(3)
	trackW := max(bounds.Width-2*padX, aiSliderTrackHeight)
	return gfx.Rect{
		X:      bounds.X + padX,
		Y:      bounds.Y + (bounds.Height-aiSliderTrackHeight)/2,
		Width:  trackW,
		Height: aiSliderTrackHeight,
	}
}

func aiSliderTravel(bounds gfx.Rect) (origin, extent float32) {
	track := aiSliderTrackBounds(bounds)
	r := track.Height / 2
	return track.X + r, max(track.Width-track.Height, 0)
}

func aiSliderThumbBounds(bounds gfx.Rect, progress float32) gfx.Rect {
	track := aiSliderTrackBounds(bounds)
	origin, extent := aiSliderTravel(bounds)
	cx := origin + extent*progress
	cy := track.Y + track.Height/2
	return gfx.Rect{
		X:      cx - aiSliderThumbDiameter/2,
		Y:      cy - aiSliderThumbDiameter/2,
		Width:  aiSliderThumbDiameter,
		Height: aiSliderThumbDiameter,
	}
}

func aiSliderIndexAt(bounds gfx.Rect, count int, x float32) int {
	if count <= 1 {
		return 0
	}
	origin, extent := aiSliderTravel(bounds)
	if extent <= 0 {
		return 0
	}
	f := min(max((x-origin)/extent, 0), 1)
	idx := int(f*float32(count-1) + 0.5)
	return min(max(idx, 0), count-1)
}

// handleAIReasoningSliderPointer processes press, drag, and release events for
// the capsule reasoning slider and returns the newly chosen level index.
func (s *aiReasoningSliderState) handlePointer(bounds gfx.Rect, count, current int, id gfx.ID, event gfx.PointerEvent) (next int, changed, handled bool) {
	if s == nil || count <= 1 || bounds.Width <= 0 {
		return current, false, false
	}
	primary := event.Button == gfx.PointerButtonPrimary || event.Button == gfx.PointerButtonNone
	switch {
	case event.Kind == gfx.PointerDown && primary && event.Target == id:
		progress := float32(current) / float32(count-1)
		thumb := aiSliderThumbBounds(bounds, progress)
		middle, half := thumb.X+thumb.Width/2, thumb.Width/2
		s.grab = 0
		if event.X >= middle-half && event.X <= middle+half {
			s.grab = event.X - middle
		}
		s.dragging = true
		next = aiSliderIndexAt(bounds, count, event.X-s.grab)
		if next != current {
			s.Burst()
		}
		return next, next != current, true
	case event.Kind == gfx.PointerMove && s.dragging:
		next = aiSliderIndexAt(bounds, count, event.X-s.grab)
		if next != current {
			s.Burst()
		}
		return next, next != current, true
	case (event.Kind == gfx.PointerUp || event.Kind == gfx.PointerExit) && s.dragging:
		s.dragging = false
		s.grab = 0
		return current, false, true
	}
	return current, false, false
}

func aiEffortAccentColor(pal *palette) gfx.Color {
	if pal != nil && pal.dark {
		return gfx.RGB(77, 168, 255)
	}
	return gfx.RGB(0, 102, 214)
}

// paintAIReasoningSlider draws the 24px capsule stepped track, unfilled dots,
// vivid azure fill with SDF-clamped luminous particles, 28px elevated circular
// thumb, and accessible RoleSlider hit region.
func paintAIReasoningSlider(canvas *gfx.Canvas, pal *palette, id gfx.ID, bounds gfx.Rect, count, index int, label, valueText string, s *aiReasoningSliderState) {
	if canvas == nil || bounds.Width <= 0 || count <= 0 {
		return
	}
	if bounds.Height <= 0 {
		bounds.Height = aiSliderHeight
	}
	index = min(max(index, 0), count-1)
	targetProgress := float32(1)
	if count > 1 {
		targetProgress = float32(index) / float32(count-1)
	}

	track := aiSliderTrackBounds(bounds)
	trackR := track.Height / 2
	origin, extent := aiSliderTravel(bounds)

	reduceMotion := canvas.ReduceMotion()
	windowActive := canvas.WindowActive()
	canAnimate := !reduceMotion && windowActive

	visualProgress := targetProgress
	dt := float32(0)
	if s != nil {
		s.ensureSeeded()
		now := canvas.Now()
		if !s.initialized || reduceMotion {
			s.visualProgress = targetProgress
			s.lastIndex = index
			s.initialized = true
			s.lastNow = now
			if reduceMotion {
				s.burstEnergy = 0
			}
		} else {
			if index != s.lastIndex {
				s.lastIndex = index
				s.Burst()
			}
			if canAnimate && now > s.lastNow {
				delta := now - s.lastNow
				if delta > aiSliderMaxDelta {
					delta = aiSliderMaxDelta
				}
				dt = float32(delta.Seconds())
			}
			s.lastNow = now
			if canAnimate {
				if dt > 0 {
					smooth := float32(1 - math.Exp(float64(-18*dt)))
					s.visualProgress += (targetProgress - s.visualProgress) * smooth
					s.burstEnergy = max(0, s.burstEnergy-dt*2.6)
				}
				if float32(math.Abs(float64(targetProgress-s.visualProgress))) < aiSliderSettleEpsilon {
					s.visualProgress = targetProgress
				}
			}
		}
		visualProgress = s.visualProgress
	}

	dark := pal != nil && pal.dark
	trackColor := gfx.RGB(228, 229, 232)
	dotColor := gfx.RGB(174, 174, 180)
	thumbColor := gfx.RGB(255, 255, 255)
	thumbBorder := gfx.RGBA(0, 0, 0, 0.08)
	shadowAlpha := float32(0.20)
	if dark {
		trackColor = gfx.RGB(43, 51, 64)
		dotColor = gfx.RGB(91, 102, 120)
		thumbColor = gfx.RGB(248, 250, 252)
		thumbBorder = gfx.RGBA(255, 255, 255, 0.30)
		shadowAlpha = 0.42
	}
	fillStart := gfx.RGB(0, 118, 255)
	fillEnd := gfx.RGB(38, 160, 255)

	// 1. Inactive capsule track.
	canvas.Rounded(track, trackR, trackColor)

	// 2. Unfilled stop dots.
	if count >= 2 {
		cy := track.Y + trackR
		dotR := aiSliderDotDiameter / 2
		for i := 0; i < count; i++ {
			stopFrac := float32(i) / float32(count-1)
			if stopFrac <= visualProgress+0.03 {
				continue
			}
			cx := origin + extent*stopFrac
			canvas.Rounded(
				gfx.Rect{X: cx - dotR, Y: cy - dotR, Width: aiSliderDotDiameter, Height: aiSliderDotDiameter},
				dotR,
				dotColor,
			)
		}
	}

	// 3. Active filled azure capsule + luminous particles.
	thumbCenterX := origin + extent*visualProgress
	if visualProgress > aiSliderVisibleEpsilon {
		fillW := min(max(track.Height, (thumbCenterX-track.X)+trackR*0.55), track.Width)
		active := gfx.Rect{X: track.X, Y: track.Y, Width: fillW, Height: track.Height}
		canvas.Rounded(active, trackR, fillStart.Mix(fillEnd, 0.35*visualProgress))
		if fillW > track.Height*1.2 {
			bandColor := fillEnd
			bandColor.Alpha = 0.38
			canvas.Rounded(
				gfx.Rect{X: active.X + fillW*0.35, Y: active.Y, Width: fillW * 0.65, Height: active.Height},
				trackR,
				bandColor,
			)
		}
		sheenInset := trackR * 0.45
		if fillW > sheenInset*2+4 {
			canvas.Rounded(
				gfx.Rect{X: active.X + sheenInset, Y: active.Y + 1, Width: fillW - sheenInset*2, Height: 2.2},
				1.1,
				gfx.RGBA(255, 255, 255, 0.14),
			)
		}
		paintAIReasoningParticles(canvas, track, thumbCenterX, visualProgress, dt, canAnimate, s)
	}

	// 4. Elevated circular white thumb.
	thumb := aiSliderThumbBounds(bounds, visualProgress)
	thumbR := thumb.Height / 2
	if !id.IsZero() && canvas.FocusVisible() == id {
		ring := fillStart
		ring.Alpha = 0.36
		canvas.Rounded(
			gfx.Rect{X: thumb.X - 2, Y: thumb.Y - 2, Width: thumb.Width + 4, Height: thumb.Height + 4},
			thumbR+2,
			ring,
		)
	}
	canvas.Shadow(thumb, thumbR, gfx.ShadowStyle{OffsetY: 2, Blur: 8}, gfx.Color{Alpha: shadowAlpha})
	canvas.RoundedBorder(thumb, thumbR, 1, thumbBorder, thumbColor)

	// 5. Slider hit & accessibility metadata.
	if !id.IsZero() {
		canvas.HitWithOptions(id, bounds, label, gfx.HitOptions{
			Role:  gfx.RoleSlider,
			Value: valueText,
			Range: gfx.ValueRange{
				Now:  float64(index),
				Min:  0,
				Max:  float64(max(count-1, 0)),
				Step: 1,
				Set:  true,
			},
		})
	}

	// 6. Schedule next frame only while actively visible and animating.
	if canAnimate && s != nil {
		settling := float32(math.Abs(float64(targetProgress-visualProgress))) >= aiSliderSettleEpsilon
		if settling || visualProgress > aiSliderVisibleEpsilon {
			canvas.RequestFrame()
		}
	}
}

func paintAIReasoningParticles(canvas *gfx.Canvas, track gfx.Rect, thumbCenterX, visualProgress, dt float32, advance bool, s *aiReasoningSliderState) {
	if s == nil {
		return
	}
	trackR := track.Height / 2
	thumbR := aiSliderThumbDiameter / 2
	usableLeft := track.X + 4
	usableRight := thumbCenterX - thumbR + 3
	usableSpan := usableRight - usableLeft
	if usableSpan < 8 {
		return
	}

	activeCount := int(float32(aiSliderParticleCount)*(0.30+0.70*visualProgress) + 0.5)
	if activeCount < 2 {
		activeCount = 2
	}
	if activeCount > aiSliderPoolSize {
		activeCount = aiSliderPoolSize
	}

	speedMult := 0.55 + 0.75*visualProgress + s.burstEnergy*1.4
	centerY := track.Y + trackR

	for i := 0; i < activeCount; i++ {
		p := &s.particles[i]
		if advance && dt > 0 {
			p.age += dt * (0.70 + 0.50*visualProgress)
			p.u += p.vx * dt * speedMult * 0.85
			p.v += p.vy*dt*speedMult + float32(math.Sin(float64(p.age*2.1+p.phase)))*0.08*dt
			if p.age >= p.life || p.u > 1.02 {
				*p = s.makeParticle(false)
			}
		}

		px := usableLeft + p.u*usableSpan
		coreR := p.baseRadius * (0.85 + 0.25*visualProgress)

		// Capsule SDF clamp at left semicircular cap so no dot pokes past
		// rounded corners even without a rounded clip mask.
		maxHalfY := trackR - coreR - 2.2
		dxFromCap := (track.X + trackR) - px
		if dxFromCap > 0 {
			inside := trackR*trackR - dxFromCap*dxFromCap
			if inside <= 0 {
				continue
			}
			maxHalfY = float32(math.Sqrt(float64(inside))) - coreR - 2.2
		}
		if maxHalfY <= 0.5 {
			continue
		}

		clampedV := min(max(p.v, -1), 1)
		py := centerY + clampedV*maxHalfY

		lifeT := min(max(p.age/p.life, 0), 1)
		lifeAlpha := float32(math.Sin(float64(lifeT * math.Pi)))
		rightFade := min(max((usableRight-px)/16, 0), 1)
		leftFade := min(max((px-track.X)/12, 0), 1)
		twinkle := 0.55 + 0.45*float32(math.Sin(float64(p.age*p.twinkleFreq*math.Pi+p.phase)))
		alpha := min(lifeAlpha*rightFade*leftFade*twinkle*(0.72+0.38*visualProgress), 1)
		if alpha < 0.03 {
			continue
		}

		maxHalo := max(trackR-float32(math.Abs(float64(py-centerY)))-0.5, coreR)
		haloR := min(coreR*aiSliderGlowScale, maxHalo)
		midR := min(haloR*0.56, maxHalo)

		canvas.Rounded(
			gfx.Rect{X: px - haloR, Y: py - haloR, Width: haloR * 2, Height: haloR * 2},
			haloR,
			gfx.RGBA(175, 226, 255, alpha*0.18),
		)
		canvas.Rounded(
			gfx.Rect{X: px - midR, Y: py - midR, Width: midR * 2, Height: midR * 2},
			midR,
			gfx.RGBA(215, 242, 255, alpha*0.38),
		)
		canvas.Rounded(
			gfx.Rect{X: px - coreR, Y: py - coreR, Width: coreR * 2, Height: coreR * 2},
			coreR,
			gfx.RGBA(255, 255, 255, alpha*0.96),
		)

		if p.isSparkle && alpha > 0.55 {
			arm := min(coreR*1.85, maxHalo)
			const bar = float32(0.9)
			glint := gfx.RGBA(255, 255, 255, alpha*0.55)
			canvas.Rounded(gfx.Rect{X: px - arm, Y: py - bar/2, Width: arm * 2, Height: bar}, bar/2, glint)
			canvas.Rounded(gfx.Rect{X: px - bar/2, Y: py - arm, Width: bar, Height: arm * 2}, bar/2, glint)
		}
	}
}
