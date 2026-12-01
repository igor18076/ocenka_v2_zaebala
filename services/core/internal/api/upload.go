package api

import (
	"bytes"
	"errors"
	"io"
	"strings"
)

// errFileTooLarge — превышен лимит размера загружаемого файла.
var errFileTooLarge = errors.New("file too large")

// allowedMIME — allowlist типов документов (ТЗ §4.1: pdf/docx/xlsx/png/jpg).
var allowedMIME = map[string]string{
	"application/pdf": "pdf",
	"application/vnd.openxmlformats-officedocument.wordprocessingml.document": "docx",
	"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet":       "xlsx",
	"image/png":  "png",
	"image/jpeg": "jpg",
}

var (
	magicPDF  = []byte("%PDF-")
	magicPNG  = []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}
	magicJPEG = []byte{0xFF, 0xD8, 0xFF}
	magicZIP  = []byte{0x50, 0x4B, 0x03, 0x04}
)

// detectMIME определяет тип по магическим байтам, не доверяя расширению и
// заголовку Content-Type от клиента. Второй результат — тип разрешён.
func detectMIME(head []byte) (string, bool) {
	switch {
	case bytes.HasPrefix(head, magicPDF):
		return "application/pdf", true
	case bytes.HasPrefix(head, magicPNG):
		return "image/png", true
	case bytes.HasPrefix(head, magicJPEG):
		return "image/jpeg", true
	case bytes.HasPrefix(head, magicZIP):
		// OOXML: docx/xlsx — это zip-контейнеры; различим по именам частей.
		// Читаем только начало файла (первые ~64 КиБ), этого достаточно,
		// потому что [Content_Types].xml/_rels идут первыми.
		if bytes.Contains(head, []byte("xl/workbook.xml")) || bytes.Contains(head, []byte("xl/")) {
			return "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", true
		}
		if bytes.Contains(head, []byte("word/document.xml")) || bytes.Contains(head, []byte("word/")) {
			return "application/vnd.openxmlformats-officedocument.wordprocessingml.document", true
		}
		return "", false
	}
	return "", false
}

// readHead читает не более n байт начала потока.
func readHead(r io.Reader, n int) ([]byte, error) {
	buf := make([]byte, n)
	read := 0
	for read < n {
		m, err := r.Read(buf[read:])
		read += m
		if err == io.EOF {
			break
		}
		if err != nil {
			return buf[:read], err
		}
	}
	return buf[:read], nil
}

// limitedReader возвращает errFileTooLarge, как только поток превысил лимит
// (файл ровно limit байт допустим).
type limitedReader struct {
	r         io.Reader
	remaining int64
}

func (l *limitedReader) Read(p []byte) (int, error) {
	n, err := l.r.Read(p)
	l.remaining -= int64(n)
	if l.remaining < 0 {
		return n, errFileTooLarge
	}
	return n, err
}

// sanitizeFilename убирает пути и управляющие символы из имени файла.
func sanitizeFilename(raw string) string {
	raw = strings.ReplaceAll(raw, "\\", "/")
	if idx := strings.LastIndex(raw, "/"); idx >= 0 {
		raw = raw[idx+1:]
	}
	raw = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7F || r == '"' || r == '\'' || r == ';' {
			return '_'
		}
		return r
	}, raw)
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "." || raw == ".." {
		raw = "document"
	}
	runes := []rune(raw)
	if len(runes) > 200 {
		raw = string(runes[len(runes)-200:])
	}
	return raw
}
