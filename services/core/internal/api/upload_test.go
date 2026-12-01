package api

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestDetectMIMEByMagicBytes(t *testing.T) {
	cases := []struct {
		name string
		head []byte
		want string
		ok   bool
	}{
		{"pdf", []byte("%PDF-1.7\n..."), "application/pdf", true},
		{"png", append(append([]byte{}, magicPNG...), 0x00), "image/png", true},
		{"jpeg", append(append([]byte{}, magicJPEG...), 0x00), "image/jpeg", true},
		{"docx", append(append([]byte{}, magicZIP...), []byte("PK\x01\x02[Content_Types].xml word/document.xml")...),
			"application/vnd.openxmlformats-officedocument.wordprocessingml.document", true},
		{"xlsx", append(append([]byte{}, magicZIP...), []byte("PK\x01\x02[Content_Types].xml xl/workbook.xml")...),
			"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", true},
		{"zip без ooxml", append(append([]byte{}, magicZIP...), []byte("secret/data.bin")...), "", false},
		{"exe", []byte("MZ\x90\x00"), "", false},
		{"html", []byte("<html><script>alert(1)</script>"), "", false},
		{"пустой", nil, "", false},
	}
	for _, tc := range cases {
		got, ok := detectMIME(tc.head)
		if ok != tc.ok || got != tc.want {
			t.Fatalf("%s: detectMIME = (%q,%v), ожидалось (%q,%v)", tc.name, got, ok, tc.want, tc.ok)
		}
	}
}

func TestDetectMIMEIgnoresExtension(t *testing.T) {
	// Клиент назвал файл .pdf, а внутри HTML — тип не подтверждается.
	if _, ok := detectMIME([]byte("<html>not a pdf</html>")); ok {
		t.Fatal("содержимое, не совпадающее с allowlist, должно отклоняться")
	}
}

func TestAllowedMIMEList(t *testing.T) {
	for mime := range allowedMIME {
		if mime == "" {
			t.Fatal("пустой MIME в allowlist")
		}
	}
	if len(allowedMIME) != 5 {
		t.Fatalf("allowlist должен содержать pdf/docx/xlsx/png/jpg, найдено %d", len(allowedMIME))
	}
}

func TestLimitedReader(t *testing.T) {
	payload := bytes.Repeat([]byte("a"), 1024)
	reader := &limitedReader{r: bytes.NewReader(payload), remaining: 1024}
	buf := make([]byte, 256)
	total := 0
	for {
		n, err := reader.Read(buf)
		total += n
		if err != nil {
			if errors.Is(err, errFileTooLarge) {
				t.Fatal("файл ровно по лимиту не должен считаться слишком большим")
			}
			break
		}
	}
	if total != len(payload) {
		t.Fatalf("прочитано %d байт из %d", total, len(payload))
	}

	big := &limitedReader{r: bytes.NewReader(bytes.Repeat([]byte("b"), 2048)), remaining: 1024}
	_, err := big.Read(make([]byte, 2048))
	if !errors.Is(err, errFileTooLarge) {
		t.Fatalf("превышение лимита должно возвращать errFileTooLarge, получено %v", err)
	}
}

func TestSanitizeFilename(t *testing.T) {
	cases := map[string]string{
		"../../etc/passwd":          "passwd",
		`C:\Windows\system32\x.exe`: "x.exe",
		"отчёт 2026.pdf":            "отчёт 2026.pdf",
		`name";drop table.pdf`:      "name__drop table.pdf",
		"":                          "document",
		"..":                        "document",
	}
	for raw, want := range cases {
		if got := sanitizeFilename(raw); got != want {
			t.Fatalf("sanitizeFilename(%q) = %q, ожидалось %q", raw, got, want)
		}
	}
	long := strings.Repeat("я", 300) + ".pdf"
	if got := sanitizeFilename(long); len([]rune(got)) > 200 {
		t.Fatalf("имя файла не обрезано: %d символов", len([]rune(got)))
	}
}

func TestSafeNext(t *testing.T) {
	cases := map[string]string{
		"/projects/1":            "/projects/1",
		"":                       "/",
		"https://evil.example/x": "/",
		"//evil.example/x":       "/",
		"javascript:alert(1)":    "/",
		"relative":               "/",
		"/projects?tab=calc":     "/projects?tab=calc",
	}
	for raw, want := range cases {
		if got := safeNext(raw); got != want {
			t.Fatalf("safeNext(%q) = %q, ожидалось %q", raw, got, want)
		}
	}
}
