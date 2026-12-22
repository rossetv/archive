//go:build dev

package main

import (
	"context"
	"fmt"
	"io"

	"github.com/rossetv/archive/internal/app"
	"github.com/rossetv/archive/internal/devtools/seed"
)

func init() {
	devCommands["seed"] = func(ctx context.Context, cfg app.Config, stdout io.Writer) error {
		a, err := app.New(ctx, cfg)
		if err != nil {
			return err
		}
		defer func() { _ = a.Close() }()
		out, err := seed.Run(ctx, a, cfg)
		if err != nil {
			return err
		}
		fmt.Fprintln(stdout, "Demo library ready. Sign in as", out.Email)
		link, _, err := app.Recover(ctx, cfg)
		if err != nil {
			return err
		}
		fmt.Fprintln(stdout, "Admin recovery link (one hour, fixes sign-in only):", link)
		fmt.Fprintln(stdout, "Or set this cookie in the browser:", out.Cookie)
		return nil
	}
}
