package rdp

import (
	"context"
	"errors"
	"net"
	"testing"
	"testing/synctest"

	"motty/internal/desktop"
)

func TestOpenCancellation(t *testing.T) {
	const address = "rdp.test:3389"
	opts := desktop.Options{Password: "test", NoH264: true}
	t.Run("before dial", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		dial := func(context.Context, string, string) (net.Conn, error) {
			t.Error("dialed for a cancelled Open")
			return nil, context.Canceled
		}
		if _, err := Open(ctx, dial, address, opts); !errors.Is(err, context.Canceled) {
			t.Fatalf("Open: %v, want cancellation", err)
		}
	})
	t.Run("pending dial", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			started := make(chan struct{})
			dial := func(dialCtx context.Context, _, _ string) (net.Conn, error) {
				close(started)
				<-dialCtx.Done()
				return nil, dialCtx.Err()
			}
			result := make(chan error, 1)
			go func() {
				_, err := Open(ctx, dial, address, opts)
				result <- err
			}()
			<-started
			cancel()
			synctest.Wait()
			select {
			case err := <-result:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("Open: %v, want cancellation", err)
				}
			default:
				t.Fatal("Open still waits for the dial timeout after cancellation")
			}
		})
	})
}
