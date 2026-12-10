// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

package baseimages_test

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/diggsweden/forge-ci/internal/app/baseimages"
	"github.com/diggsweden/forge-ci/internal/domain/errs"
)

func TestPromoteAndVerifyBaseImages_RefusesNilDependencies(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	_, err := baseimages.PromoteAndVerifyBaseImages(t.Context(), nil, nil, &out, baseimages.PromoteAndVerifyInput{})
	require.ErrorIs(t, err, errs.ErrUsage)
}
