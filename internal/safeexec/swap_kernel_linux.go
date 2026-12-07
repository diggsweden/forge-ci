// SPDX-FileCopyrightText: 2026 Digg - Agency for Digital Government
// SPDX-License-Identifier: EUPL-1.2 OR GPL-3.0-or-later

//go:build linux && !swapfixture

package safeexec

// swapFixtureBuild is false in every release build: swap state is the kernel's.
const swapFixtureBuild = false
