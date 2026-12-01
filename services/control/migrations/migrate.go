// Package migrations содержит встроенные SQL-миграции Control Service.
// Файлы лежат рядом (services/control/migrations/NNNN_*.sql) и применяются
// forward-only раннером libs/go/pgdb.Migrate с advisory lock.
package migrations

import (
	"embed"
	"io/fs"
	"strings"
)

//go:embed *.sql
var embedded embed.FS

// FS — файловая система миграций. Принимает имена как "0001_init.sql",
// так и "./0001_init.sql": pgdb.Migrate склеивает dir + "/" + name, поэтому
// префикс "./" нормализуется.
var FS fs.FS = rooted{inner: embedded}

// Dir — каталог миграций внутри FS (корень).
const Dir = "."

type rooted struct{ inner fs.FS }

func normalize(name string) string {
	name = strings.TrimPrefix(name, "./")
	if name == "" {
		return "."
	}
	return name
}

func (r rooted) Open(name string) (fs.File, error) { return r.inner.Open(normalize(name)) }

func (r rooted) ReadDir(name string) ([]fs.DirEntry, error) {
	return fs.ReadDir(r.inner, normalize(name))
}

func (r rooted) ReadFile(name string) ([]byte, error) {
	return fs.ReadFile(r.inner, normalize(name))
}
