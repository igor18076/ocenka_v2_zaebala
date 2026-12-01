package migrations

import (
	"io/fs"
	"strings"
	"testing"
)

// pgdb.Migrate читает каталог миграций и склеивает пути как dir+"/"+name.
// Тест фиксирует, что встроенные каталоги действительно доступны в такой
// форме (ошибка "./file.sql" ломает миграции на старте).
func TestMigrationDirsAreReadable(t *testing.T) {
	for _, tc := range []struct {
		name string
		fsys fs.FS
		dir  string
		want string
	}{
		{"postgres", Postgres, PostgresDir, "0001_init.sql"},
		{"clickhouse", ClickHouse, ClickHouseDir, "0001_listings.sql"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entries, err := fs.ReadDir(tc.fsys, tc.dir)
			if err != nil {
				t.Fatalf("ReadDir(%s): %v", tc.dir, err)
			}
			if len(entries) == 0 {
				t.Fatalf("no migrations in %s", tc.dir)
			}
			var names []string
			for _, e := range entries {
				names = append(names, e.Name())
			}
			if !strings.Contains(strings.Join(names, ","), tc.want) {
				t.Fatalf("expected %s in %v", tc.want, names)
			}
			if _, err := fs.ReadFile(tc.fsys, tc.dir+"/"+tc.want); err != nil {
				t.Fatalf("ReadFile(%s/%s): %v", tc.dir, tc.want, err)
			}
		})
	}
}
