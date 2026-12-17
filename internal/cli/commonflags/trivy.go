// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package commonflags

import (
	"fmt"

	"github.com/urfave/cli/v3"

	"github.com/diggsweden/forge-ci/internal/domain/errs"
	"github.com/diggsweden/forge-ci/internal/domain/security"
)

const (
	flagTrivyDB     = "trivy-db-repository"
	flagTrivyJavaDB = "trivy-java-db-repository"
	flagTrivyCache  = "trivy-cache-dir"
	flagTrivyAge    = "trivy-db-max-age"
)

// TrivyDBFlags defines the trusted source options for both planning and scanning.
func TrivyDBFlags() []cli.Flag {
	return []cli.Flag{
		&cli.StringFlag{Name: flagTrivyDB, Usage: "replace public vulnerability DB sources with a single OCI tag or digest; requires --trivy-java-db-repository"},
		&cli.StringFlag{Name: flagTrivyJavaDB, Usage: "replace public Java DB sources with a single OCI tag or digest; requires --trivy-db-repository"},
		&cli.StringFlag{Name: flagTrivyCache, Usage: "absolute directory of operator-staged Trivy databases; skips network DB updates and requires --trivy-db-max-age"},
		&cli.DurationFlag{Name: flagTrivyAge, Usage: "maximum age of both staged Trivy databases, such as 48h; requires --trivy-cache-dir"},
	}
}

// TrivyDBSources admits a source selection. Only omitted settings select public defaults.
func TrivyDBSources(cmd *cli.Command) (security.TrivyDBSources, error) {
	vulnerability, java := cmd.String(flagTrivyDB), cmd.String(flagTrivyJavaDB)
	if (cmd.IsSet(flagTrivyDB) || cmd.IsSet(flagTrivyJavaDB)) && (vulnerability == "" || java == "") {
		return security.TrivyDBSources{}, fmt.Errorf("supply both --trivy-db-repository and --trivy-java-db-repository, or omit both for public defaults: %w", errs.ErrUsage)
	}

	cache, age := cmd.String(flagTrivyCache), cmd.Duration(flagTrivyAge)
	if (cmd.IsSet(flagTrivyCache) || cmd.IsSet(flagTrivyAge)) && (cache == "" || age <= 0) {
		return security.TrivyDBSources{}, fmt.Errorf("supply both --trivy-cache-dir and a positive --trivy-db-max-age: %w", errs.ErrUsage)
	}

	return security.NewTrivyDBSources(security.TrivyDBOptions{Vulnerability: vulnerability, Java: java, CacheDir: cache, MaxAge: age})
}

// TrivyDBArgs preserves an admitted source selection across a nested CLI invocation.
func TrivyDBArgs(sources security.TrivyDBSources) []string {
	if dir, age := sources.LocalCache(); dir != "" {
		return []string{"--" + flagTrivyCache, dir, "--" + flagTrivyAge, age.String()}
	}

	if vulnerability, java := sources.Mirrors(); vulnerability != "" {
		return []string{"--" + flagTrivyDB, vulnerability, "--" + flagTrivyJavaDB, java}
	}

	return nil
}
