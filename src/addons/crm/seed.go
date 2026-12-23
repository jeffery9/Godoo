package crm

import (
	"embed"
	"fmt"

	"godoo/internal/orm"
	"godoo/internal/seed"
)

//go:embed data/crm_data.xml views/crm_views.xml
var seedFS embed.FS

const (
	dataPath  = "data/crm_data.xml"
	viewsPath = "views/crm_views.xml"
)

// Seed loads the crm module's own Odoo-style XML seed files idempotently:
// data/crm_data.xml (pipeline stages, lost reasons and the default sales
// team) followed by views/crm_views.xml (views, window actions and the CRM
// menu). It writes no records owned by other modules.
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
