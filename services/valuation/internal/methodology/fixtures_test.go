package methodology

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
)

// repoRoot поднимается от файла теста до каталога с go.mod, чтобы тесты могли
// читать фикстуры из tests/fixtures/valuation (границы владения разрешают этот
// каталог) и сверять встроенные НЦС с backend/seed/ncs-tables.json.
func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	require.True(t, ok, "runtime.Caller failed")
	dir := filepath.Dir(file)
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("go.mod not found above %s", filepath.Dir(file))
		}
		dir = parent
	}
}

// fixturePath возвращает путь к фикстуре сервиса valuation.
func fixturePath(t *testing.T, name string) string {
	t.Helper()
	return filepath.Join(repoRoot(t), "tests", "fixtures", "valuation", name)
}

// readFixture читает файл фикстуры.
func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(fixturePath(t, name))
	require.NoError(t, err, "read fixture %s", name)
	return raw
}

// decodeStrict разбирает JSON так же строго, как HTTP-слой (без неизвестных полей).
func decodeStrict(t *testing.T, raw []byte, dst any) {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	require.NoError(t, dec.Decode(dst))
}

// seedInput загружает seed-снимок из фикстуры.
func seedInput(t *testing.T) Input {
	t.Helper()
	var in Input
	decodeStrict(t, readFixture(t, "seed-input.json"), &in)
	return in
}

// newEngine создаёт вычислитель для тестов.
func newEngine(t *testing.T) *Engine {
	t.Helper()
	e, err := NewEngine()
	require.NoError(t, err)
	return e
}

// compute выполняет расчёт и требует отсутствия ошибки.
func compute(t *testing.T, e *Engine, code string, in Input) *Outcome {
	t.Helper()
	out, err := e.Compute(code, 0, in)
	require.NoError(t, err)
	require.NotNil(t, out)
	require.NotEmpty(t, out.Result.ResultHash)
	return out
}

// cloneInput глубоко копирует снимок через JSON, чтобы тесты не делили указатели.
func cloneInput(t *testing.T, in Input) Input {
	t.Helper()
	raw, err := json.Marshal(in)
	require.NoError(t, err)
	var out Input
	require.NoError(t, json.Unmarshal(raw, &out))
	return out
}
