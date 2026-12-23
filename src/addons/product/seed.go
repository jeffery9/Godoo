package product

import (
	"embed"
	"fmt"

	"godoo/internal/orm"
	"godoo/internal/seed"
)

//go:embed data/product_data.xml views/product_views.xml
var seedFS embed.FS

const (
	dataPath  = "data/product_data.xml"
	viewsPath = "views/product_views.xml"
)

// Seed loads the product module's own Odoo-style XML seed files idempotently:
// data/product_data.xml (the default All category) followed by
// views/product_views.xml (product views, window actions and the Products
// app menu). It neither reads nor writes uom records; uom seeds itself in
// its own module.
func Seed(env *orm.Env) error {
	for _, path := range []string{dataPath, viewsPath} {
		content, err := seedFS.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read seed file %s: %w", path, err)
		}
		if err := seed.XML(env, string(content)); err != nil {
			return fmt.Errorf("seed %s: %w", path, err)
		}
	}
	return nil
}
