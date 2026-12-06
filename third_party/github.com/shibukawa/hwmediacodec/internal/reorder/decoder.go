package reorder

import (
	"context"
	"io"

	"github.com/shibukawa/hwmediacodec/internal/codec"
	"github.com/shibukawa/hwmediacodec/mediaformat/annexb"
)

// Decoder wraps a decode-order backend decoder and returns its frames in
// display order. It implements codec.Decoder and codec.DisplayOrderer.
type Decoder struct {
	inner   codec.Decoder
	tracker *Tracker
	buf     buffer
	// flushing is set by Flush and cleared by Send; while set, buffered
	// frames are released in order without waiting for the reorder bound,
	// once the backend has been drained (drained).
	flushing bool
	drained  bool
	closed   bool
}

// Wrap returns a display-order decoder on top of d for codec c.
func Wrap(d codec.Decoder, c codec.Codec) *Decoder {
	return &Decoder{inner: d, tracker: NewTracker(c)}
}

// OutputsDisplayOrder implements codec.DisplayOrderer.
func (d *Decoder) OutputsDisplayOrder() bool { return true }

// Unwrap returns the backend decoder.
func (d *Decoder) Unwrap() codec.Decoder { return d.inner }

// Send implements codec.Decoder.
func (d *Decoder) Send(ctx context.Context, p codec.Packet) error {
	if d.closed {
		return codec.ErrClosed
	}
	nals := annexb.Split(p.Data)
	if len(nals) == 0 {
		if o, ok := d.inner.(codec.OrderSetter); ok {
			o.SetPacketOrder(codec.Order{})
		}
		if err := d.inner.Send(ctx, p); err != nil {
			return err // the backend reports ErrInvalidData
		}
		d.flushing = false
		d.drained = false
		return nil
	}
	next := d.tracker.tentative(nals)
	order, forward := next.Classify(nals)
	if !forward {
		*d.tracker = next
		d.flushing = false
		d.drained = false
		return nil
	}
	if o, ok := d.inner.(codec.OrderSetter); ok {
		o.SetPacketOrder(order)
	}
	if err := d.inner.Send(ctx, p); err != nil {
		return err
	}
	*d.tracker = next
	d.flushing = false
	d.drained = false
	return nil
}

// Receive implements codec.Decoder.
func (d *Decoder) Receive(ctx context.Context) (*codec.Frame, error) {
	if d.closed {
		return nil, codec.ErrClosed
	}
	if d.flushing {
		// After Flush the backend hands over the frames it still held, in
		// its own order. They all take part in the sort, so the backend is
		// drained before anything is released: a backend with a few
		// frames of delay (MediaCodec) delivers whole B-frame groups here.
		for !d.drained {
			f, err := d.inner.Receive(ctx)
			if err == io.EOF {
				d.drained = true
				break
			}
			if err != nil {
				return nil, err
			}
			d.buf.push(f)
		}
		if f := d.buf.pop(true); f != nil {
			return f, nil
		}
		return nil, io.EOF
	}
	for {
		if f := d.buf.pop(false); f != nil {
			return f, nil
		}
		f, err := d.inner.Receive(ctx)
		if err != nil {
			if err == io.EOF && d.buf.len() > 0 {
				return d.buf.pop(true), nil
			}
			return nil, err
		}
		d.buf.push(f)
	}
}

// Flush implements codec.Decoder. After it, Receive returns every buffered
// frame in display order and then io.EOF.
func (d *Decoder) Flush(ctx context.Context) error {
	if d.closed {
		return codec.ErrClosed
	}
	if err := d.inner.Flush(ctx); err != nil {
		return err
	}
	d.flushing = true
	d.tracker.Reset()
	return nil
}

// Close implements codec.Decoder.
func (d *Decoder) Close() error {
	if d.closed {
		return nil
	}
	d.closed = true
	d.buf.release()
	return d.inner.Close()
}
