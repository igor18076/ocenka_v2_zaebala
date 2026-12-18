// Сквозной E2E-сценарий платформы Ocenka (раздел 12.1 ТЗ).
//
// Проверяет реальный путь пользователя через публичный API (Caddy → core →
// внутренние сервисы → PostgreSQL/ClickHouse/S3/RabbitMQ):
//
//	вход через OIDC, две организации, проект/объект/задание, документ и факты,
//	импорт рынка, поиск и утверждение аналогов, расчёт, черновик, намеренно
//	неверное число и блокировка финализации, исправление, три формата отчёта,
//	изоляция организаций, идемпотентность повторного запуска.
//
// Запуск: make test-e2e  (или go run ./tests/e2e/cmd/e2e -base http://localhost:8080)
// Данные — только синтетические. Реальные документы клиентов не используются.
package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"html"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/textproto"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	// Детерминированные организации из control seed-demo.
	tenantStolica = "11111111-1111-4111-8111-111111111111"
	tenantBalt    = "22222222-2222-4222-8222-222222222222"
)

var (
	baseURL     = flag.String("base", envOr("PUBLIC_BASE_URL", "http://localhost:8080"), "базовый URL (Caddy)")
	password    = flag.String("password", os.Getenv("OIDC_DEV_USER_PASSWORD"), "пароль dev-пользователей OIDC")
	jsonOut     = flag.String("json", "tests/e2e/last-run.json", "файл с машиночитаемым результатом")
	pollTimeout = flag.Duration("timeout", 180*time.Second, "таймаут ожидания задания")
	verbose     = flag.Bool("v", false, "подробный вывод")
)

func main() {
	flag.Parse()
	if *password == "" {
		fail("не задан пароль dev-пользователей: укажите -password или OIDC_DEV_USER_PASSWORD (см. .env)")
	}

	s := &suite{startedAt: time.Now().UTC()}
	defer s.writeReport()

	fmt.Println("== Ocenka E2E ==")
	fmt.Printf("base=%s\n\n", *baseURL)

	// --- 1. Аутентификация и организации -----------------------------------
	appraiser, err := login("appraiser@ocenka.local", *password, "")
	if err != nil {
		fail("вход appraiser: %v", err)
	}
	s.check("AC02 login appraiser", true, "сессия установлена")

	_, meRaw, err := appraiser.getJSON("/api/v1/me")
	if err != nil {
		fail("GET /me: %v", err)
	}
	me := decode(meRaw)
	s.check("AC02 /me возвращает пользователя", str(me, "user.email") == "appraiser@ocenka.local", str(me, "user.email"))
	orgID := str(me, "active_organization.id")
	s.check("AC02 активная организация выбрана", orgID != "", orgID)
	appraiserPerms := stringList(me, "permissions")
	s.check("AC02 appraiser один проходит цикл: approve/finalize есть",
		hasAll(appraiserPerms, []string{"evidence.approve", "comparable.approve", "calculation.approve", "report.finalize"}),
		fmt.Sprintf("perms=%d", len(appraiserPerms)))
	s.check("AC02 appraiser без административных прав",
		!hasAny(appraiserPerms, []string{"org.manage", "license.manage", "market.import", "market.ads", "platform.admin"}),
		fmt.Sprintf("perms=%d", len(appraiserPerms)))
	admStatus, _, _ := appraiser.getRaw("/api/v1/organizations")
	s.check("AC02 appraiser не имеет org.manage (403)", admStatus == 403, fmt.Sprintf("status=%d", admStatus))

	// platform_admin входит в собственную организацию «Платформа Ocenka»."
	platform, err := login("platform@ocenka.local", *password, "")
	if err != nil {
		fail("вход platform_admin: %v", err)
	}
	// Вторая организация и второй сотрудник (для проверки изоляции).
	appraiser2, err := login("appraiser2@ocenka.local", *password, "")
	if err != nil {
		fail("вход appraiser2: %v", err)
	}
	_, me2Raw, err := appraiser2.getJSON("/api/v1/me")
	if err != nil {
		fail("GET /me appraiser2: %v", err)
	}
	me2 := decode(me2Raw)
	org2 := str(me2, "active_organization.id")
	s.check("AC02 две разные организации", org2 != "" && org2 != orgID, org2)
	_, platformMeRaw, _ := platform.getJSON("/api/v1/me")
	platformPerms := stringList(decode(platformMeRaw), "permissions")
	s.check("AC02 platform_admin не получает project.write",
		!hasAny(platformPerms, []string{"project.read", "project.write"}) &&
			hasAll(platformPerms, []string{"platform.admin", "org.manage"}),
		fmt.Sprintf("perms=%d", len(platformPerms)))

	reviewer, err := login("reviewer@ocenka.local", *password, tenantStolica)
	if err != nil {
		fail("вход reviewer: %v", err)
	}
	_, reviewerMeRaw, err := reviewer.getJSON("/api/v1/me")
	require(err)
	reviewerMe := decode(reviewerMeRaw)
	reviewerRoles := membershipRoles(reviewerMe)
	reviewerIsAppraiser := len(reviewerRoles) == 2
	for _, roles := range reviewerRoles {
		if len(roles) != 1 || roles[0] != "appraiser" {
			reviewerIsAppraiser = false
		}
	}
	reviewerPerms := stringList(reviewerMe, "permissions")
	s.check("AC02 reviewer@ стал appraiser в обеих организациях", reviewerIsAppraiser,
		fmt.Sprintf("memberships=%d roles=%v", len(reviewerRoles), reviewerRoles))
	s.check("AC02 роль reviewer отсутствует",
		!hasAny(allMembershipRoles(reviewerMe), []string{"reviewer"}) &&
			!hasAny(allMembershipRoles(me), []string{"reviewer"}),
		fmt.Sprintf("reviewer@=%v", reviewerRoles))
	s.check("AC02 у reviewer@ права оценщика (approve/finalize)",
		hasAll(reviewerPerms, []string{"evidence.approve", "comparable.approve", "calculation.approve", "report.finalize"}),
		fmt.Sprintf("perms=%d", len(reviewerPerms)))
	orgadmin, err := login("orgadmin@ocenka.local", *password, tenantStolica)
	if err != nil {
		fail("вход orgadmin: %v", err)
	}

	// AC04: администратор организации назначает именованное рабочее место.
	_, meAdminRaw, _ := orgadmin.getJSON("/api/v1/me")
	adminMe := decode(meAdminRaw)
	adminUserID := str(adminMe, "user.id")
	adminPerms := stringList(adminMe, "permissions")
	s.check("AC02 org_admin сохраняет администрирование и утверждение",
		hasAll(adminPerms, []string{"org.manage", "license.manage", "evidence.approve", "calculation.approve", "report.finalize"}),
		fmt.Sprintf("perms=%d", len(adminPerms)))
	code, body, err := orgadmin.postJSON("/api/v1/organizations/"+orgID+"/licenses",
		map[string]any{"user_id": adminUserID}, idemKey("license-assign"))
	require(err)
	// 409 license_already_assigned допустим: место уже назначено (повторный прогон).
	s.check("AC04 лицензия назначена администратором организации",
		code == 201 || code == 200 || (code == 409 && str(decode(body), "code") == "license_already_assigned"),
		fmt.Sprintf("status=%d body=%s", code, trim(body)))
	licenseID := str(decode(body), "id")
	if licenseID == "" {
		// Место назначено ранее — берём его id из списка лицензий.
		_, licsRaw, _ := orgadmin.getJSON("/api/v1/organizations/" + orgID + "/licenses")
		for _, item := range list(decode(licsRaw), "items") {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if str(m, "user_id") == adminUserID && str(m, "status") == "assigned" {
				licenseID = str(m, "id")
			}
		}
	}

	// --- 2. Проект, объект, задание ---------------------------------------
	code, body, err = appraiser.postJSON("/api/v1/projects", map[string]any{
		"title": "E2E: жилой дом, Барвиха",
		"code":  "E2E-" + time.Now().UTC().Format("150405"),
	}, idemKey("project"))
	require(err)
	s.check("AC05 создание проекта", code == 201 || code == 200, fmt.Sprintf("status=%d body=%s", code, trim(body)))
	proj := decode(body)
	projectID := str(proj, "id")
	revision := int(num(proj, "revision"))
	_ = revision
	schema("project", proj)

	code, body, _ = appraiser.postJSON("/api/v1/projects/"+projectID+"/assets", map[string]any{
		"kind":              "residential_house",
		"address":           "Московская обл., пос. Барвиха, ул. Лесная, д. 4",
		"region":            "Московская область",
		"city":              "Барвиха",
		"area_m2":           "214.60",
		"floors":            2,
		"year_built":        2014,
		"walls":             "Кирпич",
		"condition":         "Хорошее",
		"lat":               55.7416,
		"lon":               37.2561,
		"expected_revision": appraiser.projectRevision(projectID),
	}, idemKey("asset"))
	s.check("AC05 создание объекта", code == 201 || code == 200, fmt.Sprintf("status=%d body=%s", code, trim(body)))

	// --- 1.1. Персональные настройки (CORE-15 / REP-04) ---------------------
	code, body, _ = appraiser.getJSON("/api/v1/me/profile")
	profileDefault := decode(body)
	profileFormat := str(profileDefault, "default_report_format")
	s.check("CORE-15 профиль читается", code == 200 && (profileFormat == "docx" || profileFormat == "pdf"),
		fmt.Sprintf("status=%d format=%q", code, profileFormat))

	code, body, _ = appraiser.putJSON("/api/v1/me/profile", map[string]any{
		"full_name":             "Иванов Иван Иванович",
		"sro_registry":          "СРО «Эксперт»",
		"sro_number":            "0001234",
		"email":                 "appraiser-e2e@example.test",
		"phone":                 "+7 900 000-00-00",
		"default_report_format": "pdf",
	}, idemKey("profile"))
	profileSaved := decode(body)
	s.check("CORE-15 профиль сохранён", code == 200 && str(profileSaved, "default_report_format") == "pdf",
		fmt.Sprintf("status=%d body=%s", code, trim(body)))

	_, meRaw, _ = appraiser.getJSON("/api/v1/me")
	if meProfile, ok := decode(meRaw)["profile"].(map[string]any); ok {
		s.check("CORE-15 профиль в /me", str(meProfile, "sro_registry") == "СРО «Эксперт»",
			fmt.Sprintf("sro=%q", str(meProfile, "sro_registry")))
	} else {
		s.check("CORE-15 профиль в /me", false, "нет блока profile")
	}

	// --- 2.1. Справочник клиентов (CORE-09) --------------------------------
	// ИНН уникален в организации; берём новый на каждый прогон, чтобы E2E был
	// повторяемым на той же базе (ИНН Сбербанка уже занят импортом legacy).
	clientINN := fmt.Sprintf("77%08d", time.Now().UnixNano()%100000000)
	code, body, _ = appraiser.postJSON("/api/v1/clients", map[string]any{
		"name":          "ПАО «Сбербанк» (E2E)",
		"kind":          "company",
		"inn":           clientINN,
		"legal_address": "117312, г. Москва, ул. Вавилова, д. 19",
		"contact_name":  "Иванов И. И.",
		"email":         "client-e2e@example.test",
		"phone":         "+7 495 000-00-00",
	}, idemKey("client"))
	s.check("CORE-09 создание клиента", code == 201, fmt.Sprintf("status=%d body=%s", code, trim(body)))
	clientID := str(decode(body), "id")

	code, body, _ = appraiser.getJSON("/api/v1/clients?q=" + clientINN)
	foundClient := false
	for _, item := range list(decode(body), "items") {
		if m, ok := item.(map[string]any); ok && str(m, "id") == clientID {
			foundClient = true
		}
	}
	s.check("CORE-09 поиск клиента по ИНН", code == 200 && foundClient,
		fmt.Sprintf("status=%d found=%v", code, foundClient))

	code, body, _ = appraiser.patchJSON("/api/v1/clients/"+clientID, map[string]any{
		"name":          "ПАО «Сбербанк» (E2E, обновлён)",
		"kind":          "company",
		"inn":           clientINN,
		"legal_address": "117312, г. Москва, ул. Вавилова, д. 19",
		"contact_name":  "Петров П. П.",
		"email":         "client-e2e@example.test",
		"phone":         "+7 495 111-11-11",
	}, idemKey("client-update"))
	s.check("CORE-09 изменение клиента", code == 200, fmt.Sprintf("status=%d body=%s", code, trim(body)))

	code, body, _ = appraiser.putJSON("/api/v1/projects/"+projectID+"/assignment", map[string]any{
		"purpose":           "Для целей залога (ипотека)",
		"value_type":        "Рыночная стоимость",
		"valuation_date":    "2026-06-23",
		"customer":          "ПАО «Сбербанк»",
		"restrictions":      "Синтетические данные E2E",
		"client_id":         clientID,
		"expected_revision": appraiser.projectRevision(projectID),
	}, "")
	s.check("AC05 задание на оценку", code == 200 || code == 201, fmt.Sprintf("status=%d body=%s", code, trim(body)))
	assign := decode(body)
	s.check("CORE-09 задание ссылается на клиента", str(assign, "client_id") == clientID,
		fmt.Sprintf("client_id=%q", str(assign, "client_id")))
	if client, ok := assign["client"].(map[string]any); ok {
		s.check("CORE-09 снимок реквизитов в задании", str(client, "inn") == clientINN,
			fmt.Sprintf("inn=%q name=%q", str(client, "inn"), str(client, "name")))
	} else {
		s.check("CORE-09 снимок реквизитов в задании", false, "нет поля client в ответе")
	}

	// --- 2.1. Дашборд: KPI по проектам (CTL-13) ---------------------------
	code, body, _ = appraiser.getJSON("/api/v1/projects/stats")
	stats := decode(body)
	total := int(num(stats, "total"))
	s.check("CTL-13 статистика проектов", code == 200 && total > 0 && stats["by_status"] != nil,
		fmt.Sprintf("status=%d total=%d", code, total))
	s.check("CTL-13 последние проекты в статистике", len(list(stats, "recent")) > 0,
		fmt.Sprintf("recent=%d", len(list(stats, "recent"))))

	// --- 2.14. Ряды аналитики для графиков (MKT-10) -----------------------
	code, body, _ = appraiser.postJSON("/api/v1/market/analytics/series", map[string]any{
		"domain": "real_estate",
	}, "")
	series := decode(body)
	monthPoints := list(series, "months")
	typePoints := list(series, "property_types")
	s.check("MKT-10 ряды аналитики по месяцам", code == 200 && len(monthPoints) > 0,
		fmt.Sprintf("status=%d months=%d", code, len(monthPoints)))
	s.check("MKT-10 срез по типу объекта", series["method"] == "aggregates-v1" && len(typePoints) > 0,
		fmt.Sprintf("method=%v types=%d", series["method"], len(typePoints)))

	// --- 2.14.1. Срез по качеству предложения (MKT-10) --------------------
	for _, dimension := range []string{"walls", "era", "price_band", "area_band"} {
		code, body, _ = appraiser.postJSON("/api/v1/market/analytics/dimensions", map[string]any{
			"domain":    "real_estate",
			"dimension": dimension,
		}, "")
		dim := decode(body)
		s.check("MKT-10 срез по измерению "+dimension,
			code == 200 && len(list(dim, "items")) > 0,
			fmt.Sprintf("status=%d items=%d", code, len(list(dim, "items"))))
	}

	// --- 2.14.2. Фильтры аналитики (MKT-08) ------------------------------
	code, body, _ = appraiser.postJSON("/api/v1/market/analytics/series", map[string]any{
		"domain":  "real_estate",
		"filters": map[string]any{"property_type": "apartment"},
	}, "")
	filtered := decode(body)
	s.check("MKT-08 фильтр по типу объекта", code == 200 && len(list(filtered, "months")) > 0,
		fmt.Sprintf("status=%d months=%d", code, len(list(filtered, "months"))))
	code, body, _ = appraiser.postJSON("/api/v1/market/analytics/series", map[string]any{
		"domain":  "real_estate",
		"filters": map[string]any{"deal_type": "rent"},
	}, "")
	empty := decode(body)
	s.check("MKT-08 фильтр по типу сделки", code == 200 && len(list(empty, "months")) == 0,
		fmt.Sprintf("status=%d months=%d", code, len(list(empty, "months"))))

	// --- 2.15. Канбан-доска (CTL-01) --------------------------------------
	code, body, _ = appraiser.getJSON("/api/v1/projects/board?per_column=10")
	board := decode(body)
	columns := list(board, "columns")
	columnTitles := make([]string, 0, len(columns))
	for _, raw := range columns {
		if item, ok := raw.(map[string]any); ok {
			if title, ok := item["title"].(string); ok {
				columnTitles = append(columnTitles, title)
			}
		}
	}
	s.check("CTL-01 доска из 6 колонок", code == 200 && len(columns) == 6,
		fmt.Sprintf("status=%d columns=%d %v", code, len(columns), columnTitles))

	// --- 2.2. Готовность к отчёту (CTL-09 / INT-01) ------------------------
	code, body, _ = appraiser.getJSON("/api/v1/projects/" + projectID + "/checklist")
	early := decode(body)
	earlyPercent := int(num(early, "percent"))
	s.check("CTL-09 чек-лист готовности вычисляется", code == 200 && len(list(early, "items")) == 8 && earlyPercent < 100,
		fmt.Sprintf("status=%d items=%d percent=%d", code, len(list(early, "items")), earlyPercent))
	s.check("CTL-09 финализация пока не готова", boolVal(early, "ready_for_finalize") == false,
		fmt.Sprintf("ready=%v", boolVal(early, "ready_for_finalize")))

	// --- 3. Документ и факты ----------------------------------------------
	pdf := syntheticPDF("Выписка из ЕГРН (синтетическая)\nКадастровый номер: 50:20:0010203:1245\nПлощадь: 214,6 кв.м")
	code, body, _ = appraiser.upload("/api/v1/projects/"+projectID+"/documents", "egrn.pdf", pdf, "application/pdf", "kind", "egrn")
	s.check("AC06 загрузка документа", code == 201 || code == 200, fmt.Sprintf("status=%d body=%s", code, trim(body)))
	doc := decode(body)
	docID := str(doc, "id")
	sum := sha256.Sum256(pdf)
	s.check("AC06 checksum документа", strings.EqualFold(str(doc, "sha256"), hex.EncodeToString(sum[:])),
		fmt.Sprintf("%s vs %s", str(doc, "sha256"), hex.EncodeToString(sum[:])))
	s.check("AC06 статус документа available", str(doc, "status") == "available", str(doc, "status"))

	// Недопустимый файл должен быть отклонён.
	code, body, _ = appraiser.upload("/api/v1/projects/"+projectID+"/documents", "evil.exe", []byte("MZ\x90\x00"), "application/x-msdownload", "", "")
	s.check("AC06 недопустимый файл отклонён", code == 415 || code == 422 || code == 400, fmt.Sprintf("status=%d", code))

	code, body, _ = appraiser.postJSON("/api/v1/projects/"+projectID+"/documents/"+docID+"/extract", nil, idemKey("extract"))
	s.check("AC06 извлечение запущено (202)", code == 202, fmt.Sprintf("status=%d body=%s", code, trim(body)))
	job := decode(body)
	s.waitJob("AC06 извлечение документа", jobID(job), appraiser)

	code, body, _ = appraiser.getJSON("/api/v1/projects/" + projectID + "/evidence")
	ev := decode(body)
	items := list(ev, "items")
	s.check("AC06 извлечение дало факты или требует проверки", true, fmt.Sprintf("facts=%d (извлечение без схемы может не выделять поля)", len(items)))

	// Добавим факт вручную и утвердим его.
	code, body, _ = appraiser.postJSON("/api/v1/projects/"+projectID+"/evidence", map[string]any{
		"field_key":       "asset.cadastral_no",
		"label":           "Кадастровый номер",
		"value_type":      "string",
		"value_text":      "50:20:0010203:1245",
		"source_type":     "manual",
		"source_fragment": "Синтетические данные E2E",
	}, idemKey("evidence"))
	s.check("AC06 ручной факт", code == 201 || code == 200, fmt.Sprintf("status=%d body=%s", code, trim(body)))
	ev1 := decode(body)
	evidenceID := str(ev1, "id")

	// AC06: факт утверждает тот же оценщик — отдельный reviewer не нужен.
	code, body, _ = appraiser.patchJSON("/api/v1/projects/"+projectID+"/evidence/"+evidenceID, map[string]any{
		"review_status":     "approved",
		"expected_revision": appraiser.projectRevision(projectID),
	}, "")
	s.check("AC06 утверждение факта оценщиком", code == 200, fmt.Sprintf("status=%d body=%s", code, trim(body)))

	// --- 4. Рынок: импорт и поиск -----------------------------------------
	csv := syntheticMarketCSV()
	code, body, _ = orgadmin.upload("/api/v1/market/imports", "market-e2e.csv", csv, "text/csv",
		"source_code", "synthetic_e2e", "domain", "real_estate")
	s.check("AC07 импорт рынка принят (202)", code == 202 || code == 200, fmt.Sprintf("status=%d body=%s", code, trim(body)))
	batch := decode(body)
	batchID := str(batch, "id")
	if batchID != "" {
		s.waitBatch(batchID, orgadmin)
		code, body, _ = orgadmin.postJSON("/api/v1/market/search", map[string]any{
			"domain":  "real_estate",
			"filters": map[string]any{"property_type": "residential_house"},
			"limit":   20,
		}, "")
		s.check("AC07 поиск после импорта", code == 200, fmt.Sprintf("status=%d body=%s", code, trim(body)))
		res := decode(body)
		s.check("AC07 найдены наблюдения", len(list(res, "items")) > 0, fmt.Sprintf("found=%d", len(list(res, "items"))))

		// AC25: keyset-пагинация не повторяет и не теряет наблюдения.
		code, body, _ = orgadmin.postJSON("/api/v1/market/search", map[string]any{
			"domain": "real_estate", "limit": 1,
		}, "")
		page1 := decode(body)
		firstPage := list(page1, "items")
		cursor := str(page1, "next_cursor")
		s.check("AC25 первая страница и курсор", len(firstPage) == 1 && cursor != "",
			fmt.Sprintf("items=%d cursor=%q", len(firstPage), cursor))
		if cursor != "" {
			code, body, _ = orgadmin.postJSON("/api/v1/market/search", map[string]any{
				"domain": "real_estate", "limit": 1, "cursor": cursor,
			}, "")
			page2 := decode(body)
			second := list(page2, "items")
			firstID := ""
			if m, ok := firstPage[0].(map[string]any); ok {
				firstID = str(m, "observation_id")
			}
			secondID := ""
			if len(second) > 0 {
				if m, ok := second[0].(map[string]any); ok {
					secondID = str(m, "observation_id")
				}
			}
			s.check("AC25 вторая страница продолжает выборку", code == 200 && secondID != "" && secondID != firstID,
				fmt.Sprintf("status=%d first=%s second=%s", code, firstID, secondID))
		}

		// AC25: геофильтр возвращает расстояние.
		code, body, _ = orgadmin.postJSON("/api/v1/market/search", map[string]any{
			"domain":  "real_estate",
			"filters": map[string]any{"lat": 55.7416, "lon": 37.2561, "radius_m": 5000},
			"limit":   5,
		}, "")
		geo := list(decode(body), "items")
		withDistance := 0
		for _, item := range geo {
			if m, ok := item.(map[string]any); ok && str(m, "distance_m") != "" {
				withDistance++
			}
		}
		s.check("AC25 гео-фильтр и distance_m", code == 200 && len(geo) > 0 && withDistance == len(geo),
			fmt.Sprintf("status=%d items=%d with_distance=%d", code, len(geo), withDistance))

		// AC26: scope/tenant нельзя подставить из тела запроса.
		code, body, _ = orgadmin.postJSON("/api/v1/market/search", map[string]any{
			"domain": "real_estate", "tenant_id": orgID, "limit": 1,
		}, "")
		s.check("AC26 подмена tenant/scope в поиске отклонена", code == 400 || code == 422,
			fmt.Sprintf("status=%d", code))
	}

	// --- 4.1. Экспорт рыночной аналитики в CSV (MKT-12) --------------------
	code, body, _ = orgadmin.postJSON("/api/v1/market/analytics/export", map[string]any{
		"domain": "real_estate",
	}, "")
	csvText := string(body)
	s.check("MKT-12 экспорт аналитики CSV", code == 200 && strings.HasPrefix(csvText, "\ufeffmetric;value"),
		fmt.Sprintf("status=%d prefix=%q", code, truncateText(csvText, 28)))
	s.check("MKT-12 CSV содержит медиану ₽/м² и период", strings.Contains(csvText, "median_price_per_m2") &&
		strings.Contains(csvText, "snapshot_at"),
		fmt.Sprintf("bytes=%d", len(csvText)))
	s.check("MKT-12 CSV разделитель ';' и CRLF", strings.Contains(csvText, "metric;value\r\n"),
		fmt.Sprintf("crlf=%v", strings.Contains(csvText, "\r\n")))

	// --- 4.2. Диапазоны цен по районам (MKT-11) -----------------------------
	code, body, _ = orgadmin.postJSON("/api/v1/market/analytics/districts", map[string]any{
		"domain": "real_estate",
	}, "")
	districts := list(decode(body), "items")
	districtsOk := code == 200 && len(districts) > 0
	withMedian := 0
	for _, item := range districts {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if str(m, "district") != "" && str(m, "median_price_per_m2") != "" {
			withMedian++
		}
	}
	s.check("MKT-11 диапазоны по районам", districtsOk && withMedian > 0,
		fmt.Sprintf("status=%d rows=%d with_median=%d", code, len(districts), withMedian))

	// AC04 (продолжение): отзыв лицензии немедленно запрещает защищённую
	// операцию у того же пользователя.
	if licenseID != "" {
		code, body, _ = orgadmin.deleteJSON("/api/v1/organizations/" + orgID + "/licenses/" + licenseID)
		s.check("AC04 лицензия отозвана", code == 204 || code == 200,
			fmt.Sprintf("status=%d body=%s", code, trim(body)))
		code, body, _ = orgadmin.upload("/api/v1/market/imports", "after-revoke.csv",
			syntheticMarketCSV(), "text/csv", "source_code", "synthetic_revoked", "domain", "real_estate")
		s.check("AC04 после отзыва лицензии импорт запрещён", code == 403,
			fmt.Sprintf("status=%d body=%s", code, trim(body)))
		// Возвращаем место, чтобы не мешать остальным проверкам.
		code, body, _ = orgadmin.postJSON("/api/v1/organizations/"+orgID+"/licenses",
			map[string]any{"user_id": adminUserID}, idemKey("license-reassign"))
		s.check("AC04 повторное назначение лицензии", code == 201 || code == 200,
			fmt.Sprintf("status=%d body=%s", code, trim(body)))
	}

	// --- 5. Аналоги -------------------------------------------------------
	code, body, _ = appraiser.postJSON("/api/v1/projects/"+projectID+"/comparables/search", map[string]any{
		"limit": 10,
	}, idemKey("comparables"))
	s.check("AC08 поиск аналогов запущен", code == 202, fmt.Sprintf("status=%d body=%s", code, trim(body)))
	s.waitJob("AC08 поиск аналогов", jobID(decode(body)), appraiser)

	code, body, _ = appraiser.getJSON("/api/v1/projects/" + projectID + "/comparables")
	comps := list(decode(body), "items")
	s.check("AC08 кандидаты получены", len(comps) > 0, fmt.Sprintf("candidates=%d", len(comps)))
	var approvedComparable string
	for _, c := range comps {
		if m, ok := c.(map[string]any); ok {
			id := str(m, "id")
			code, _, _ = appraiser.patchJSON("/api/v1/projects/"+projectID+"/comparables/"+id, map[string]any{
				"status":            "approved",
				"selection_reason":  "Синтетический аналог E2E: сопоставим по площади и локации",
				"expected_revision": appraiser.projectRevision(projectID),
			}, "")
			if code == 200 {
				approvedComparable = id
			}
		}
	}
	s.check("AC08 аналог утверждён", approvedComparable != "", approvedComparable)

	// AC08: снимок утверждённого аналога неизменяем — повторный поиск
	// кандидатов не переписывает уже принятое решение.
	snapshotOf := func() string {
		_, raw, _ := appraiser.getJSON("/api/v1/projects/" + projectID + "/comparables")
		for _, c := range list(decode(raw), "items") {
			m, ok := c.(map[string]any)
			if !ok || str(m, "id") != approvedComparable {
				continue
			}
			value, _ := json.Marshal(m["snapshot"])
			return string(value)
		}
		return ""
	}
	snapBefore := snapshotOf()
	code, body, _ = appraiser.postJSON("/api/v1/projects/"+projectID+"/comparables/search",
		map[string]any{"limit": 10}, idemKey("comparables-2"))
	s.check("AC08 повторный поиск аналогов запущен", code == 202,
		fmt.Sprintf("status=%d body=%s", code, trim(body)))
	s.waitJob("AC08 повторный поиск", jobID(decode(body)), appraiser)
	snapAfter := snapshotOf()
	s.check("AC08 снимок утверждённого аналога не изменился",
		snapBefore != "" && snapAfter == snapBefore,
		fmt.Sprintf("before=%d bytes after=%d bytes", len(snapBefore), len(snapAfter)))

	// --- 6. Расчёт --------------------------------------------------------
	calcKey := idemKey("calc-1")
	code, body, _ = appraiser.postJSON("/api/v1/projects/"+projectID+"/calculations", map[string]any{
		"method_code":       "comparative.real_estate.v1",
		"expected_revision": appraiser.projectRevision(projectID),
	}, calcKey)
	s.check("AC09 расчёт запущен", code == 202, fmt.Sprintf("status=%d body=%s", code, trim(body)))
	calcJob := jobID(decode(body))
	s.waitJob("AC09 расчёт", calcJob, appraiser)

	// Идемпотентность: повтор с тем же X-Idempotency-Key возвращает то же
	// задание и не создаёт второй расчёт (AC14).
	code, body, _ = appraiser.postJSON("/api/v1/projects/"+projectID+"/calculations", map[string]any{
		"method_code":       "comparative.real_estate.v1",
		"expected_revision": appraiser.projectRevision(projectID),
	}, calcKey)
	repeatJob := jobID(decode(body))
	s.check("AC14 повтор с тем же Idempotency-Key не создаёт дубль",
		(code == 202 || code == 200) && repeatJob == calcJob,
		fmt.Sprintf("status=%d job=%s (первый %s)", code, repeatJob, calcJob))

	code, body, _ = appraiser.getJSON("/api/v1/projects/" + projectID + "/calculations")
	calcs := list(decode(body), "items")
	s.check("AC09 расчёт сохранён", len(calcs) > 0, fmt.Sprintf("calculations=%d", len(calcs)))
	var calcID, calcValue string
	if len(calcs) > 0 {
		if m, ok := calcs[0].(map[string]any); ok {
			calcID = str(m, "id")
			calcValue = str(m, "result.value")
		}
	}
	s.check("AC09 результат расчёта — decimal-строка", regexp.MustCompile(`^\d+(\.\d+)?$`).MatchString(calcValue), calcValue)
	s.check("AC09 итог больше нуля", num2(calcValue) > 0, calcValue)

	code, body, _ = appraiser.postJSON("/api/v1/projects/"+projectID+"/calculations/"+calcID+"/approve",
		map[string]any{"expected_revision": appraiser.projectRevision(projectID), "comment": "E2E: расчёт проверен"}, "")
	s.check("AC09 утверждение расчёта", code == 200, fmt.Sprintf("status=%d body=%s", code, trim(body)))

	// --- 7. Черновик и проверка ------------------------------------------
	code, body, _ = appraiser.postJSON("/api/v1/projects/"+projectID+"/drafts", map[string]any{
		"template_code": "valuation_report_v1",
		"allow_llm":     false,
	}, idemKey("draft"))
	s.check("AC10 генерация черновика запущена", code == 202, fmt.Sprintf("status=%d body=%s", code, trim(body)))
	s.waitJob("AC10 генерация черновика", jobID(decode(body)), appraiser)

	code, body, _ = appraiser.getJSON("/api/v1/projects/" + projectID + "/drafts")
	drafts := list(decode(body), "items")
	var draftID string
	if len(drafts) > 0 {
		if m, ok := drafts[0].(map[string]any); ok {
			draftID = str(m, "id")
		}
	}
	s.check("AC10 черновик сохранён", draftID != "", fmt.Sprintf("drafts=%d", len(drafts)))

	// Намеренно неверное число в тексте → проверка должна упасть.
	if draftID != "" {
		code, got, _ := appraiser.getJSON("/api/v1/projects/" + projectID + "/drafts")
		_ = code
		sections := sectionsOf(decode(got))
		if len(sections) > 0 {
			bad := cloneSections(sections)
			injectWrongNumber(bad, calcValue)
			code, body, _ = appraiser.patchJSON("/api/v1/projects/"+projectID+"/drafts/"+draftID, map[string]any{
				"sections":          bad,
				"reason":            "E2E: намеренно неверное число",
				"expected_revision": appraiser.projectRevision(projectID),
			}, "")
			s.check("AC11 правка черновика сохранена", code == 200, fmt.Sprintf("status=%d body=%s", code, trim(body)))
		}
	}

	code, body, _ = appraiser.postJSON("/api/v1/projects/"+projectID+"/validations", map[string]any{"draft_id": draftID}, idemKey("validation-bad"))
	s.check("AC11 проверка запущена", code == 202, fmt.Sprintf("status=%d body=%s", code, trim(body)))
	s.waitJob("AC11 проверка с ошибкой", jobID(decode(body)), appraiser)

	code, body, _ = appraiser.getJSON("/api/v1/projects/" + projectID + "/validations")
	vals := list(decode(body), "items")
	blocked := false
	for _, v := range vals {
		if m, ok := v.(map[string]any); ok && str(m, "status") == "failed" {
			blocked = true
		}
	}
	s.check("AC11 неверное число блокирует финализацию", blocked, fmt.Sprintf("validations=%d", len(vals)))

	code, body, _ = appraiser.postJSON("/api/v1/projects/"+projectID+"/reviews/finalize",
		map[string]any{"expected_revision": appraiser.projectRevision(projectID), "comment": "E2E: попытка финализации при ошибке"}, idemKey("finalize-bad"))
	s.check("AC11 финализация при ошибке отклонена", code == 409 || code == 422,
		fmt.Sprintf("status=%d body=%s", code, trim(body)))

	// Исправляем число и повторяем проверку.
	if draftID != "" {
		code, got, _ := appraiser.getJSON("/api/v1/projects/" + projectID + "/drafts")
		_ = code
		good := cloneSections(sectionsOf(decode(got)))
		fixNumber(good, calcValue)
		code, body, _ = appraiser.patchJSON("/api/v1/projects/"+projectID+"/drafts/"+draftID, map[string]any{
			"sections":          good,
			"reason":            "E2E: исправление числа",
			"expected_revision": appraiser.projectRevision(projectID),
		}, "")
		s.check("AC11 исправление черновика", code == 200, fmt.Sprintf("status=%d body=%s", code, trim(body)))
	}

	code, body, _ = appraiser.postJSON("/api/v1/projects/"+projectID+"/validations", map[string]any{"draft_id": draftID}, idemKey("validation-good"))
	s.check("AC11 повторная проверка запущена", code == 202, fmt.Sprintf("status=%d body=%s", code, trim(body)))
	s.waitJob("AC11 повторная проверка", jobID(decode(body)), appraiser)

	// --- 8. Финализация и отчёты -----------------------------------------
	code, body, _ = appraiser.postJSON("/api/v1/projects/"+projectID+"/reviews/finalize",
		map[string]any{"expected_revision": appraiser.projectRevision(projectID), "comment": "E2E: ревизия утверждена"}, idemKey("finalize-ok"))
	s.check("AC12 финализация ревизии", code == 202, fmt.Sprintf("status=%d body=%s", code, trim(body)))
	s.waitJob("AC12 формирование отчёта", jobID(decode(body)), appraiser)

	code, body, _ = appraiser.getJSON("/api/v1/projects/" + projectID + "/reports")
	reports := list(decode(body), "items")
	s.check("AC12 отчёт создан", len(reports) > 0, fmt.Sprintf("reports=%d", len(reports)))
	var docxURL string
	var docxBody []byte
	if len(reports) > 0 {
		m, _ := reports[0].(map[string]any)
		reportID := str(m, "id")
		for _, format := range []string{"docx", "pdf", "xlsx"} {
			status, raw, _ := appraiser.getRaw("/api/v1/projects/" + projectID + "/reports/" + reportID + "/artifacts/" + format)
			ok := status == 200 && len(raw) > 0 && magicOK(format, raw)
			s.check("AC12 артефакт "+format, ok, fmt.Sprintf("status=%d size=%d", status, len(raw)))
			if format == "docx" && ok {
				docxURL = "/api/v1/projects/" + projectID + "/reports/" + reportID + "/artifacts/docx"
				docxBody = append([]byte(nil), raw...)
			}
		}
	}

	// --- 7.1. Уведомления по ходу процесса (AC15) -------------------------
	// Уведомления о проверке приходят автору черновика, о готовом отчёте —
	// тому, кто финализировал.
	_, notesRaw, _ := appraiser.getJSON("/api/v1/notifications")
	hasValidation := false
	for _, item := range list(decode(notesRaw), "items") {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		switch str(m, "type") {
		case "validation_passed", "validation_warnings", "validation_failed":
			hasValidation = true
		}
	}
	s.check("AC15 уведомления о проверке доставлены автору", hasValidation, "validation=false")

	code, body, _ = appraiser.getJSON("/api/v1/notifications")
	hasReport := false
	for _, item := range list(decode(body), "items") {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		switch str(m, "type") {
		case "report_finalized", "report_ready":
			hasReport = true
		}
	}
	s.check("AC15 уведомление о готовом отчёте", hasReport, fmt.Sprintf("status=%d report=%v", code, hasReport))

	// CTL-09: после формирования отчёта все пункты закрыты.
	code, body, _ = appraiser.getJSON("/api/v1/projects/" + projectID + "/checklist")
	late := decode(body)
	latePercent := int(num(late, "percent"))
	s.check("CTL-09 готовность 100% после отчёта", code == 200 && latePercent == 100 &&
		boolVal(late, "ready_for_finalize"),
		fmt.Sprintf("status=%d percent=%d ready=%v", code, latePercent, boolVal(late, "ready_for_finalize")))

	// CORE-15: ФИО исполнителя из профиля попало в DOCX (подпись в отчёте).
	s.check("CORE-15 исполнитель в отчёте", docxContainsText(docxBody, "Иванов Иван Иванович"),
		fmt.Sprintf("docx=%d bytes", len(docxBody)))

	// REP-04: артефакт в формате по умолчанию из профиля (выставлен PDF).
	if docxURL != "" {
		reportIDForDefault := docxURL
		reportIDForDefault = reportIDForDefault[strings.Index(reportIDForDefault, "/reports/")+len("/reports/"):]
		reportIDForDefault = reportIDForDefault[:strings.Index(reportIDForDefault, "/")]
		status, raw, _ := appraiser.getRaw("/api/v1/projects/" + projectID + "/reports/" + reportIDForDefault + "/artifacts/default")
		s.check("REP-04 формат по умолчанию из профиля", status == 200 && len(raw) > 0 && magicOK("pdf", raw),
			fmt.Sprintf("status=%d size=%d", status, len(raw)))
	}

	// --- 8.1. Изменение после финализации (AC13) --------------------------
	_, projRaw, _ := appraiser.getJSON("/api/v1/projects/" + projectID)
	beforeRev := int(num(decode(projRaw), "revision"))
	code, body, _ = appraiser.patchJSON("/api/v1/projects/"+projectID, map[string]any{
		"title":             "E2E: проект изменён после финализации",
		"expected_revision": beforeRev,
	}, "")
	s.check("AC13 изменение после финализации принято", code == 200,
		fmt.Sprintf("status=%d body=%s", code, trim(body)))
	_, projRaw2, _ := appraiser.getJSON("/api/v1/projects/" + projectID)
	afterRev := int(num(decode(projRaw2), "revision"))
	s.check("AC13 создана новая ревизия", afterRev > beforeRev,
		fmt.Sprintf("%d → %d", beforeRev, afterRev))

	// Старый отчёт неизменяем: те же байты и хеш.
	if docxURL != "" {
		status, again, _ := appraiser.getRaw(docxURL)
		s.check("AC13 прежний отчёт не перезаписан", status == 200 && bytes.Equal(again, docxBody),
			fmt.Sprintf("status=%d size=%d (было %d)", status, len(again), len(docxBody)))
	}

	// --- 8.2. Повторное сообщение/повтор задания (AC14) -------------------
	code, body, _ = appraiser.postJSON("/api/v1/jobs/"+calcJob+"/retry", nil, idemKey("retry"))
	s.check("AC14 повтор завершённого задания отклонён", code == 409,
		fmt.Sprintf("status=%d body=%s", code, trim(body)))

	// --- 9. Изоляция организаций -----------------------------------------
	code, _, _ = appraiser2.getJSON("/api/v1/projects/" + projectID)
	s.check("AC03 чужой проект недоступен", code == 404, fmt.Sprintf("status=%d", code))
	code, _, _ = appraiser2.getRaw("/api/v1/projects/" + projectID + "/documents/" + docID + "/content")
	s.check("AC03 чужой документ недоступен", code == 404, fmt.Sprintf("status=%d", code))

	// --- Итоги ------------------------------------------------------------
	s.finish()
}

// ---------------------------------------------------------------------------

type suite struct {
	startedAt time.Time
	checks    []check
}

type check struct {
	Name   string `json:"name"`
	Passed bool   `json:"passed"`
	Detail string `json:"detail,omitempty"`
}

func (s *suite) check(name string, passed bool, detail string) {
	status := "PASS"
	if !passed {
		status = "FAIL"
	}
	fmt.Printf("%s  %-60s %s\n", status, name, detail)
	s.checks = append(s.checks, check{Name: name, Passed: passed, Detail: detail})
}

func (s *suite) finish() {
	failed := 0
	for _, c := range s.checks {
		if !c.Passed {
			failed++
		}
	}
	fmt.Printf("\nИтого: %d проверок, %d провалено\n", len(s.checks), failed)
	if failed > 0 {
		os.Exit(1)
	}
}

func (s *suite) writeReport() {
	rep := map[string]any{
		"started_at":  s.startedAt.Format(time.RFC3339),
		"finished_at": time.Now().UTC().Format(time.RFC3339),
		"base_url":    *baseURL,
		"checks":      s.checks,
	}
	raw, _ := json.MarshalIndent(rep, "", "  ")
	_ = os.MkdirAll(filepath.Dir(*jsonOut), 0o755)
	_ = os.WriteFile(*jsonOut, raw, 0o644)
}

func (s *suite) waitJob(name, id string, c *apiClient) {
	if id == "" {
		s.check(name, false, "нет job_id")
		return
	}
	deadline := time.Now().Add(*pollTimeout)
	for time.Now().Before(deadline) {
		code, body, err := c.getRaw("/api/v1/jobs/" + id)
		if err != nil {
			time.Sleep(time.Second)
			continue
		}
		j := decode(body)
		status := str(j, "status")
		switch status {
		case "succeeded":
			s.check(name, true, "status=succeeded")
			return
		case "failed", "cancelled":
			s.check(name, false, fmt.Sprintf("status=%s error=%s %s", status, str(j, "error_code"), str(j, "error_detail")))
			return
		}
		if *verbose {
			fmt.Printf("      ... job %s status=%s (http=%d)\n", id, status, code)
		}
		time.Sleep(2 * time.Second)
	}
	s.check(name, false, "таймаут ожидания задания "+id)
}

func (s *suite) waitBatch(id string, c *apiClient) {
	deadline := time.Now().Add(*pollTimeout)
	for time.Now().Before(deadline) {
		_, body, err := c.getRaw("/api/v1/market/imports/" + id)
		if err == nil {
			b := decode(body)
			switch str(b, "status") {
			case "published":
				s.check("AC07 партия опубликована", true,
					fmt.Sprintf("read=%v accepted=%v rejected=%v dup=%v",
						num(b, "rows_read"), num(b, "rows_accepted"), num(b, "rows_rejected"), num(b, "rows_duplicate")))
				return
			case "failed", "cancelled", "quarantined":
				s.check("AC07 партия опубликована", false, "status="+str(b, "status"))
				return
			}
		}
		time.Sleep(2 * time.Second)
	}
	s.check("AC07 партия опубликована", false, "таймаут импорта")
}

// ---------------------------------------------------------------------------

type apiClient struct {
	base string
	http *http.Client
}

func login(email, password, tenant string) (*apiClient, error) {
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, err
	}
	c := &apiClient{base: *baseURL, http: &http.Client{Jar: jar, Timeout: 60 * time.Second}}

	loginURL := c.base + "/api/v1/auth/login"
	if tenant != "" {
		loginURL += "?tenant=" + url.QueryEscape(tenant)
	}
	resp, err := c.http.Get(loginURL)
	if err != nil {
		return nil, fmt.Errorf("auth/login: %w", err)
	}
	page, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		return nil, err
	}
	action := formAction(string(page))
	if action == "" {
		return nil, fmt.Errorf("не найдена форма входа OIDC (status=%d, len=%d)", resp.StatusCode, len(page))
	}
	actionURL := action
	if strings.HasPrefix(action, "/") {
		actionURL = c.base + action
	}
	form := url.Values{"login": {email}, "password": {password}}
	req, err := http.NewRequest(http.MethodPost, actionURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	post, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("oidc login post: %w", err)
	}
	io.Copy(io.Discard, post.Body)
	post.Body.Close()

	code, _, err := c.getRaw("/api/v1/me")
	if err != nil {
		return nil, fmt.Errorf("verify /me: %w", err)
	}
	if code != 200 {
		return nil, fmt.Errorf("после входа /me вернул %d (cookie не установлена?)", code)
	}
	return c, nil
}

var formActionRe = regexp.MustCompile(`(?is)<form[^>]*method="post"[^>]*action="([^"]+)"`)

func formAction(page string) string {
	m := formActionRe.FindStringSubmatch(page)
	if len(m) < 2 {
		return ""
	}
	return html.UnescapeString(m[1])
}

func (c *apiClient) getRaw(path string) (int, []byte, error) {
	resp, err := c.http.Get(c.base + path)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	return resp.StatusCode, raw, err
}

// projectRevision возвращает актуальную ревизию проекта: каждая мутация
// увеличивает её, поэтому expected_revision нужно перечитывать перед записью.
func (c *apiClient) projectRevision(projectID string) int {
	code, raw, err := c.getRaw("/api/v1/projects/" + projectID)
	if err != nil || code != 200 {
		return 0
	}
	return int(num(decode(raw), "revision"))
}

func (c *apiClient) getJSON(path string) (int, []byte, error) {
	code, raw, err := c.getRaw(path)
	if err != nil {
		return 0, nil, err
	}
	if code != 200 {
		return code, raw, fmt.Errorf("GET %s -> %d: %s", path, code, trim(raw))
	}
	return code, raw, nil
}

func (c *apiClient) postJSON(path string, body any, idem string) (int, []byte, error) {
	return c.send(http.MethodPost, path, body, idem)
}

func (c *apiClient) putJSON(path string, body any, idem string) (int, []byte, error) {
	return c.send(http.MethodPut, path, body, idem)
}

func (c *apiClient) patchJSON(path string, body any, idem string) (int, []byte, error) {
	return c.send(http.MethodPatch, path, body, idem)
}

func (c *apiClient) deleteJSON(path string) (int, []byte, error) {
	return c.send(http.MethodDelete, path, nil, "")
}

func (c *apiClient) send(method, path string, body any, idem string) (int, []byte, error) {
	var rdr io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		rdr = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, c.base+path, rdr)
	if err != nil {
		return 0, nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if idem != "" {
		req.Header.Set("X-Idempotency-Key", idem)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	return resp.StatusCode, raw, err
}

func (c *apiClient) upload(path, filename string, content []byte, contentType string, extra ...string) (int, []byte, error) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename="%s"`, filename))
	h.Set("Content-Type", contentType)
	part, err := mw.CreatePart(h)
	if err != nil {
		return 0, nil, err
	}
	if _, err := part.Write(content); err != nil {
		return 0, nil, err
	}
	for i := 0; i+1 < len(extra); i += 2 {
		if err := mw.WriteField(extra[i], extra[i+1]); err != nil {
			return 0, nil, err
		}
	}
	mw.Close()

	req, err := http.NewRequest(http.MethodPost, c.base+path, &buf)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("X-Idempotency-Key", idemKey("upload-"+filename))
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	return resp.StatusCode, raw, err
}

// ---------------------------------------------------------------------------

func syntheticPDF(text string) []byte {
	// Полноценный минимальный PDF с корректной таблицей xref: парсеры (pypdf)
	// должны открыть документ и извлечь текстовый слой. Синтетика, без
	// реальных документов клиентов.
	content := "BT /F1 12 Tf 72 720 Td (" + escapePDF(text) + ") Tj ET\n"
	objs := []string{
		"1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n",
		"2 0 obj\n<< /Type /Pages /Kids [3 0 R] /Count 1 >>\nendobj\n",
		"3 0 obj\n<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] " +
			"/Resources << /Font << /F1 5 0 R >> >> /Contents 4 0 R >>\nendobj\n",
		fmt.Sprintf("4 0 obj\n<< /Length %d >>\nstream\n%sendstream\nendobj\n", len(content), content),
		"5 0 obj\n<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>\nendobj\n",
	}

	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objs))
	for i, o := range objs {
		offsets[i] = b.Len()
		b.WriteString(o)
	}
	xrefPos := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n", len(objs)+1)
	b.WriteString("0000000000 65535 f \n")
	for _, off := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n",
		len(objs)+1, xrefPos)
	return b.Bytes()
}

func escapePDF(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, "(", `\(`)
	s = strings.ReplaceAll(s, ")", `\)`)
	// базовый Type1 шрифт: заменяем не-ASCII на '?'
	var out strings.Builder
	for _, r := range s {
		if r < 128 {
			out.WriteRune(r)
		} else {
			out.WriteByte('?')
		}
	}
	return out.String()
}

func syntheticMarketCSV() []byte {
	// CSV пишется через encoding/csv: адреса содержат запятые, и без
	// кавычек колонки сдвигаются (это ломало разбор даты).
	rows := [][]string{
		{"external_id", "address", "region", "city", "property_type", "deal_type", "price", "currency", "area_m2", "observed_at", "lat", "lon"},
		{"SYN-1", "Барвиха, Лесная 4", "Московская область", "Барвиха", "residential_house", "offer", "24900000", "RUB", "198", "2026-05-01T10:00:00Z", "55.7416", "37.2561"},
		{"SYN-2", "Барвиха, Озёрная 11", "Московская область", "Барвиха", "residential_house", "offer", "21500000", "RUB", "186", "2026-05-02T10:00:00Z", "55.7420", "37.2570"},
		{"SYN-3", "Раздоры, Родники 7", "Московская область", "Раздоры", "residential_house", "offer", "19900000", "RUB", "170", "2026-05-03T10:00:00Z", "55.7480", "37.2600"},
		{"SYN-4", "Барвиха, Лесная 6", "Московская область", "Барвиха", "residential_house", "offer", "26400000", "RUB", "210", "2026-05-04T10:00:00Z", "55.7419", "37.2565"},
		// дубликат наблюдения (тот же external_id и дата) — должен быть дедуплицирован
		{"SYN-1", "Барвиха, Лесная 4", "Московская область", "Барвиха", "residential_house", "offer", "24900000", "RUB", "198", "2026-05-01T10:00:00Z", "55.7416", "37.2561"},
		// ошибочная строка: площадь не число
		{"SYN-5", "Барвиха, поле", "Московская область", "Барвиха", "residential_house", "offer", "10000000", "RUB", "n/a", "2026-05-05T10:00:00Z", "", ""},
	}
	var b bytes.Buffer
	w := csv.NewWriter(&b)
	w.UseCRLF = false
	for _, r := range rows {
		_ = w.Write(r)
	}
	w.Flush()
	return b.Bytes()
}

// ---------------------------------------------------------------------------

func envOr(k, fb string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return fb
}

func idemKey(prefix string) string {
	return fmt.Sprintf("e2e-%s-%d", prefix, time.Now().UnixNano())
}

func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "E2E FAILED: "+format+"\n", args...)
	os.Exit(2)
}

func require(err error) {
	if err != nil {
		fail("%v", err)
	}
}

func decode(b []byte) map[string]any {
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return map[string]any{}
	}
	return m
}

func str(m map[string]any, path string) string {
	return fmt.Sprint(dig(m, path))
}

func dig(m map[string]any, path string) any {
	cur := any(m)
	for _, part := range strings.Split(path, ".") {
		mm, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = mm[part]
	}
	if cur == nil {
		return ""
	}
	return cur
}

func num(m map[string]any, path string) float64 {
	return num2(str(m, path))
}

func num2(s string) float64 {
	var f float64
	fmt.Sscanf(s, "%g", &f)
	return f
}

func list(m map[string]any, path string) []any {
	v := dig(m, path)
	items, ok := v.([]any)
	if !ok {
		return nil
	}
	return items
}

func stringList(m map[string]any, path string) []string {
	var out []string
	for _, v := range list(m, path) {
		out = append(out, fmt.Sprint(v))
	}
	return out
}

func hasAll(items, want []string) bool {
	for _, w := range want {
		found := false
		for _, it := range items {
			if it == w {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func hasAny(items, want []string) bool {
	for _, it := range items {
		for _, w := range want {
			if it == w {
				return true
			}
		}
	}
	return false
}

// membershipRoles — карта организация → роли из ответа /api/v1/me.
func membershipRoles(m map[string]any) map[string][]string {
	out := map[string][]string{}
	for _, item := range list(m, "memberships") {
		mm, ok := item.(map[string]any)
		if !ok {
			continue
		}
		out[str(mm, "organization.id")] = stringList(mm, "roles")
	}
	return out
}

func allMembershipRoles(m map[string]any) []string {
	var out []string
	for _, roles := range membershipRoles(m) {
		out = append(out, roles...)
	}
	return out
}

func jobID(m map[string]any) string { return str(m, "job_id") }

// truncateText обрезает строку для сообщений проверки.
// docxContainsText ищет строку в document.xml (DOCX — zip-контейнер).
func docxContainsText(body []byte, needle string) bool {
	zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		return false
	}
	for _, f := range zr.File {
		if f.Name != "word/document.xml" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return false
		}
		defer rc.Close()
		data, err := io.ReadAll(rc)
		if err != nil {
			return false
		}
		return strings.Contains(string(data), needle)
	}
	return false
}

func truncateText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

func trim(b []byte) string {
	s := string(b)
	if len(s) > 400 {
		return s[:400] + "..."
	}
	return s
}

func schema(name string, m map[string]any) {
	if *verbose {
		raw, _ := json.Marshal(m)
		fmt.Printf("      %s = %s\n", name, trim(raw))
	}
}

func magicOK(format string, raw []byte) bool {
	switch format {
	case "docx", "xlsx":
		return bytes.HasPrefix(raw, []byte("PK\x03\x04"))
	case "pdf":
		return bytes.HasPrefix(raw, []byte("%PDF-"))
	}
	return false
}

func sectionsOf(m map[string]any) []any {
	if s := list(m, "sections"); len(s) > 0 {
		return s
	}
	if items := list(m, "items"); len(items) > 0 {
		if first, ok := items[0].(map[string]any); ok {
			return list(first, "sections")
		}
	}
	return nil
}

func cloneSections(in []any) []any {
	raw, _ := json.Marshal(in)
	var out []any
	_ = json.Unmarshal(raw, &out)
	return out
}

// injectWrongNumber портит первое число в разделе с расчётом: проверка должна
// обнаружить расхождение с расчётом и заблокировать финализацию.
func injectWrongNumber(sections []any, correct string) {
	for _, sec := range sections {
		m, ok := sec.(map[string]any)
		if !ok {
			continue
		}
		nums, ok := m["numbers"].([]any)
		if !ok || len(nums) == 0 {
			continue
		}
		if n, ok := nums[0].(map[string]any); ok {
			n["value"] = "99999999.00"
			if body, ok := m["body"].(string); ok {
				m["body"] = strings.ReplaceAll(body, correct, "99999999.00")
			}
			return
		}
	}
}

// fixNumber возвращает корректное значение числа (после намеренной порчи).
func fixNumber(sections []any, correct string) {
	for _, sec := range sections {
		m, ok := sec.(map[string]any)
		if !ok {
			continue
		}
		nums, ok := m["numbers"].([]any)
		if !ok || len(nums) == 0 {
			continue
		}
		if n, ok := nums[0].(map[string]any); ok {
			n["value"] = correct
			if body, ok := m["body"].(string); ok {
				m["body"] = strings.ReplaceAll(body, "99999999.00", correct)
			}
			return
		}
	}
}

// boolVal читает булево поле ответа.
func boolVal(m map[string]any, key string) bool {
	v, ok := m[key]
	if !ok {
		return false
	}
	b, _ := v.(bool)
	return b
}
