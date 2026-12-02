package localevidence

import (
	"context"
	"errors"
	"time"

	"github.com/kombifyio/stackkits/internal/confinedfs"
)

func PocketIDConfigurationLock(root string) func(context.Context) (func(), error) {
	return func(ctx context.Context) (func(), error) {
		for {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			unlock, err := AcquireCustodyLock(root, ".stackkit/custody/pocketid/configuration", 1)
			if err == nil {
				return unlock, nil
			}
			var busy *confinedfs.OutputLockBusyError
			if !errors.As(err, &busy) {
				return nil, err
			}
			timer := time.NewTimer(20 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, ctx.Err()
			case <-timer.C:
			}
		}
	}
}
