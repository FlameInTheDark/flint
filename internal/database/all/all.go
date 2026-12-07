// Package all blank-imports every database driver so their init()
// functions register the engines. Import it once (workspace) instead of
// listing drivers at each call site.
package all

import (
	_ "github.com/FlameInTheDark/flint/internal/database/drivers"
)
