// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package commonflags

import (
	"time"

	"github.com/urfave/cli/v3"
)

// The retry pair: how many times a command tries a remote read, and how long
// it waits before trying again. Each command keeps its own default, usage and
// sources (env or plan key); the names and types are one family.
const (
	FlagRetryAttempts = "retry-attempts"
	FlagRetryDelay    = "retry-delay"
)

// RetryAttempts is the shared "--retry-attempts" flag.
func RetryAttempts(value int, usage string, sources cli.ValueSourceChain) *cli.IntFlag {
	return &cli.IntFlag{Name: FlagRetryAttempts, Value: value, Sources: sources, Usage: usage}
}

// RetryDelay is the shared "--retry-delay" flag, a Go duration such as 10s.
func RetryDelay(value time.Duration, usage string, sources cli.ValueSourceChain) *cli.DurationFlag {
	return &cli.DurationFlag{Name: FlagRetryDelay, Value: value, Sources: sources, Usage: usage}
}
