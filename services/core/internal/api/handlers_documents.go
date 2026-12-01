package api

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"ocenka/libs/go/authz"
	"ocenka/libs/go/httpx"
	"ocenka/services/core/internal/store"
)

// handleListDocuments отдаёт метаданные документов проекта.
func (s *Server) handleListDocuments(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	projectID, err := pathUUID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	items, err := s.store.ListDocuments(r.Context(), p, projectID, meta)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	respond(w, http.StatusOK, map[string]any{"items": items})
}

// handleUploadDocument принимает multipart-файл, проверяет магические байты,
// считает sha256 по потоку и пишет в S3 без буферизации в память.
func (s *Server) handleUploadDocument(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	projectID, err := pathUUID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if p.TenantID == uuid.Nil {
		s.fail(w, r, httpx.Forbidden("tenant_required", "Не выбрана организация"))
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, s.cfg.MaxUploadBytes+(8<<20))
	reader, err := r.MultipartReader()
	if err != nil {
		s.fail(w, r, httpx.New(http.StatusUnsupportedMediaType, "multipart_required",
			"Ожидается multipart/form-data с полем file"))
		return
	}

	var (
		filename string
		kind     string
		mime     string
		key      string
		sha      string
		size     int64
	)
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			s.fail(w, r, httpx.BadRequest("invalid_multipart", "Некорректный multipart-запрос"))
			return
		}
		switch part.FormName() {
		case "kind":
			raw, _ := io.ReadAll(io.LimitReader(part, 64))
			kind = strings.TrimSpace(string(raw))
			_ = part.Close()
		case "file":
			if filename != "" {
				_ = part.Close()
				s.fail(w, r, httpx.BadRequest("multiple_files", "Загрузите один файл за запрос"))
				return
			}
			filename = sanitizeFilename(part.FileName())
			head, err := readHead(part, 64<<10)
			if err != nil {
				_ = part.Close()
				s.fail(w, r, httpx.BadRequest("upload_failed", "Не удалось прочитать файл"))
				return
			}
			detected, ok := detectMIME(head)
			if !ok {
				_ = part.Close()
				s.fail(w, r, httpx.New(http.StatusUnsupportedMediaType, "unsupported_file_type",
					"Недопустимый тип файла. Разрешены: PDF, DOCX, XLSX, PNG, JPG"))
				return
			}
			mime = detected
			key = fmt.Sprintf("%s/%s/%s/%s", p.TenantID, projectID, uuid.NewString(), filename)
			payload := &limitedReader{
				r:         io.MultiReader(bytes.NewReader(head), part),
				remaining: s.cfg.MaxUploadBytes,
			}
			sha, size, err = s.blobs.Put(r.Context(), key, payload, mime)
			_ = part.Close()
			if err != nil {
				s.removeQuietly(r, key)
				if errors.Is(err, errFileTooLarge) {
					s.fail(w, r, httpx.New(http.StatusRequestEntityTooLarge, "file_too_large",
						fmt.Sprintf("Файл больше допустимых %d байт", s.cfg.MaxUploadBytes)))
					return
				}
				s.log.Warn("upload failed", "error", err)
				s.fail(w, r, httpx.New(http.StatusBadGateway, "storage_unavailable",
					"Хранилище файлов недоступно, повторите позже"))
				return
			}
		default:
			_, _ = io.Copy(io.Discard, io.LimitReader(part, 1<<20))
			_ = part.Close()
		}
	}
	if filename == "" || key == "" {
		s.fail(w, r, httpx.Unprocessable("file_required", "Не передан файл",
			[]httpx.FieldError{{Field: "file", Code: "required", Message: "Приложите файл документа"}}))
		return
	}
	doc, err := s.store.CreateDocument(r.Context(), p, projectID, store.NewDocument{
		Filename: filename, Mime: mime, SizeBytes: size, Sha256: sha,
		Kind: kind, S3Bucket: s.cfg.S3Bucket, S3Key: key,
	}, meta)
	if err != nil {
		s.removeQuietly(r, key)
		s.fail(w, r, err)
		return
	}
	respond(w, http.StatusCreated, doc)
}

func (s *Server) removeQuietly(r *http.Request, key string) {
	if key == "" {
		return
	}
	if err := s.blobs.Remove(r.Context(), key); err != nil {
		s.log.Warn("blob cleanup failed", "error", err)
	}
}

// handleGetDocument отдаёт метаданные документа.
func (s *Server) handleGetDocument(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	projectID, err := pathUUID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	documentID, err := pathUUID(r, "document_id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	doc, err := s.store.GetDocument(r.Context(), p, projectID, documentID, meta)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	respond(w, http.StatusOK, doc)
}

// handleDocumentContent потоково отдаёт оригинал после проверки прав.
func (s *Server) handleDocumentContent(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	projectID, err := pathUUID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	documentID, err := pathUUID(r, "document_id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	doc, err := s.store.GetDocument(r.Context(), p, projectID, documentID, meta)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if doc.Status != "available" {
		s.fail(w, r, httpx.Conflict("document_not_ready", "Документ не подтверждён и недоступен для скачивания"))
		return
	}
	body, err := s.blobs.Get(r.Context(), doc.S3Key)
	if err != nil {
		s.log.Warn("blob get failed", "error", err)
		s.fail(w, r, httpx.New(http.StatusBadGateway, "storage_unavailable",
			"Хранилище файлов недоступно, повторите позже"))
		return
	}
	defer func() { _ = body.Close() }()

	w.Header().Set("Content-Type", doc.Mime)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox")
	w.Header().Set("Cache-Control", "private, max-age=0, must-revalidate")
	w.Header().Set("ETag", `"`+doc.Sha256+`"`)
	w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(doc.Filename))
	if doc.SizeBytes > 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(doc.SizeBytes, 10))
	}
	w.WriteHeader(http.StatusOK)
	if _, err := io.Copy(w, body); err != nil {
		s.log.Warn("document stream failed", "error", err)
	}
}

// handleExtractDocument запускает извлечение фактов (202 + job).
func (s *Server) handleExtractDocument(w http.ResponseWriter, r *http.Request, p authz.Principal, meta store.RequestMeta) {
	projectID, err := pathUUID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	documentID, err := pathUUID(r, "document_id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	job, err := s.store.RequestExtraction(r.Context(), p, projectID, documentID, meta)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	respond(w, http.StatusAccepted, map[string]any{"job_id": job.ID, "status": job.Status})
}
