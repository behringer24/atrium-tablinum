package edition

import "io/fs"

// An edition may bring tables of its own. Its migrations are SQL files in the format of the core's
// (internal/db/migrations): they run after the core's at every start, in their own sequence, with their
// own record of what was applied, so that the numbers of the two never meet. The community edition has
// none.

var migrations fs.FS

// RegisterMigrations names the directory of an edition's migrations (*.sql at its top level). It is
// meant to be called from init(); a second call replaces the first.
func RegisterMigrations(fsys fs.FS) { migrations = fsys }

// Migrations is the directory registered by the edition; nil if there is none.
func Migrations() fs.FS { return migrations }
