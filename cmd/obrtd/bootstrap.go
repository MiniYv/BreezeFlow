package main

import (
	"context"

	"obrt/internal/boot"
)

func run(ctx context.Context, opts boot.Options) error {
	return boot.Run(ctx, opts)
}
