package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"ocenka/libs/go/httpx"
	"ocenka/services/core/internal/domain"
)

// ---------------------------------------------------------------- readiness

// ReadinessRequest — запрос серверной проверки готовности к расчёту.
type ReadinessRequest struct {
	MethodCode    string         `json:"method_code,omitempty"`
	MethodVersion int            `json:"method_version,omitempty"`
	Parameters    map[string]any `json:"parameters,omitempty"`
}

// ReadinessCondition — одно проверенное условие. Blocking=false — информация/
// предупреждение; поле Action задаёт, куда перейти пользователю.
type ReadinessCondition struct {
	Key         string `json:"key"`
	Label       string `json:"label"`
	OK          bool   `json:"ok"`
	Blocking    bool   `json:"blocking"`
	Detail      string `json:"detail,omitempty"`
	Action      string `json:"action,omitempty"`
	ActionTab   string `json:"action_tab,omitempty"`
	ActionLabel string `json:"action_label,omitempty"`
}

type ReadinessAction struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Tab   string `json:"tab"`
}

type ReadinessComparableCounts struct {
	Total    int `json:"total"`
	Proposed int `json:"proposed"`
	Selected int `json:"selected"`
	Approved int `json:"approved"`
	Rejected int `json:"rejected"`
	NotUsed  int `json:"not_used"`
	Excluded int `json:"excluded"`
	Required int `json:"required"`
	Min      int `json:"min"`
}

type ReadinessEvidenceCounts struct {
	Approved int `json:"approved"`
	Proposed int `json:"proposed"`
	Conflict int `json:"conflict"`
	Rejected int `json:"rejected"`
	Pending  int `json:"pending"`
}

type ReadinessCounts struct {
	Comparables ReadinessComparableCounts `json:"comparables"`
	Evidence    ReadinessEvidenceCounts   `json:"evidence"`
	Asset       bool                      `json:"asset"`
	AssetAreaM2 *float64                  `json:"asset_area_m2,omitempty"`
}

// CalculationReadiness — результат проверки готовности (публичный JSON).
type CalculationReadiness struct {
	Ready                  bool                 `json:"ready"`
	Summary                string               `json:"summary"`
	MethodCode             string               `json:"method_code"`
	MethodVersion          int                  `json:"method_version"`
	MethodTitle            string               `json:"method_title,omitempty"`
	Approach               string               `json:"approach,omitempty"`
	ProjectID              string               `json:"project_id,omitempty"`
	ProjectRevision        int                  `json:"project_revision"`
	ProjectStatus          string               `json:"project_status"`
	Requirements           *MethodRequirements  `json:"requirements,omitempty"`
	Conditions             []ReadinessCondition `json:"conditions"`
	MissingCharacteristics []string             `json:"missing_characteristics"`
	DataErrors             []string             `json:"data_errors"`
	Warnings               []string             `json:"warnings"`
	NextActions            []ReadinessAction    `json:"next_actions"`
	Counts                 ReadinessCounts      `json:"counts"`
	CheckedAt              string               `json:"checked_at"`
	ValidationPerformed    bool                 `json:"validation_performed"`
	ValidationError        string               `json:"validation_error,omitempty"`
}

// CalculationPreview — результат preview: readiness + подготовленный вход и
// параметры для передачи в valuation validate / RequestCalculation.
type CalculationPreview struct {
	ProjectID       uuid.UUID            `json:"project_id"`
	ProjectCode     string               `json:"project_code"`
	ProjectRevision int                  `json:"project_revision"`
	ProjectStatus   string               `json:"project_status"`
	Readiness       CalculationReadiness `json:"readiness"`
	Input           map[string]any       `json:"-"`
	ValuationInput  map[string]any       `json:"-"`
	HasInput        bool                 `json:"has_input"`
	Parameters      map[string]any       `json:"-"`
	MethodCode      string               `json:"method_code"`
	MethodVersion   int                  `json:"method_version"`
}

func actionForCondition(key string) (tab, label string) {
	switch key {
	case "project_status":
		return "overview", "Открыть обзор проекта"
	case "method":
		return "methods", "Выбрать методику"
	case "object", "subject_area":
		return "object", "Перейти к объекту оценки"
	case "facts_reviewed":
		return "evidence", "Перейти к фактам"
	case "comparables_required", "comparables_quality":
		return "comparables", "Перейти к аналогам"
	case "method_parameters":
		return "calculation", "Заполнить параметры расчёта"
	}
	return "overview", "Перейти к разделу"
}

func makeCondition(key, label string, ok, blocking bool, detail string) ReadinessCondition {
	c := ReadinessCondition{Key: key, Label: label, OK: ok, Blocking: blocking, Detail: detail}
	if !ok {
		c.Action, c.ActionTab = key, "overview"
		c.ActionLabel = "Перейти к разделу"
		if key == "project_status" {
			c.ActionTab = "history"
			c.ActionLabel = "Открыть историю проекта"
		} else {
			c.ActionTab, c.ActionLabel = actionForCondition(key)
		}
	}
	return c
}

// floatFromAny читает число из JSON-значения (число/строка).
func floatFromAny(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case float32:
		return float64(x), true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	case string:
		s := strings.TrimSpace(strings.ReplaceAll(x, " ", ""))
		// В данных/ручном вводе встречается десятичная запятая ("54,5").
		if strings.Contains(s, ",") && !strings.Contains(s, ".") {
			s = strings.Replace(s, ",", ".", 1)
		}
		f, err := strconv.ParseFloat(s, 64)
		return f, err == nil
	}
	return 0, false
}

// comparableSnapshotValid проверяет минимальные данные утверждённого аналога.
func comparableSnapshotValid(snapshot map[string]any) (price, area float64, ok bool) {
	if snapshot == nil {
		return 0, 0, false
	}
	pv, pok := floatFromAny(snapshot["price"])
	av, aok := floatFromAny(snapshot["area_m2"])
	if !pok || !aok || pv <= 0 || av <= 0 {
		return pv, av, false
	}
	return pv, av, true
}

func readinessEvidenceCounts(ctx context.Context, tx pgx.Tx, tenantID, projectID uuid.UUID) (ReadinessEvidenceCounts, error) {
	var e ReadinessEvidenceCounts
	err := tx.QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE review_status = 'approved'),
		       count(*) FILTER (WHERE review_status = 'proposed'),
		       count(*) FILTER (WHERE review_status = 'conflict'),
		       count(*) FILTER (WHERE review_status = 'rejected')
		FROM evidence WHERE tenant_id = $1 AND project_id = $2`, tenantID, projectID).
		Scan(&e.Approved, &e.Proposed, &e.Conflict, &e.Rejected)
	e.Pending = e.Proposed + e.Conflict
	return e, err
}

func readinessComparableCounts(ctx context.Context, tx pgx.Tx, tenantID, projectID uuid.UUID) (ReadinessComparableCounts, error) {
	var c ReadinessComparableCounts
	rows, err := tx.Query(ctx, `
		SELECT status, count(*) FROM comparable_snapshots
		WHERE tenant_id = $1 AND project_id = $2 GROUP BY status`, tenantID, projectID)
	if err != nil {
		return c, err
	}
	defer rows.Close()
	for rows.Next() {
		var st string
		var n int
		if err := rows.Scan(&st, &n); err != nil {
			return c, err
		}
		switch st {
		case "proposed":
			c.Proposed = n
		case "selected":
			c.Selected = n
		case "approved":
			c.Approved = n
		case "rejected":
			c.Rejected = n
		case "not_used":
			c.NotUsed = n
		case "excluded":
			c.Excluded = n
		}
		c.Total += n
	}
	return c, rows.Err()
}

// evaluateReadinessCore выполняет core-часть проверки внутри транзакции;
// внешняя валидация входов (valuation) добавляется в API-слое.
func (s *Store) evaluateReadinessCore(ctx context.Context, tx pgx.Tx, p Principal, project *Project,
	methodCode string, methodVersion int, params map[string]any) (CalculationReadiness, map[string]any, error) {

	code, ver := resolveMethod(project, methodCode, methodVersion)
	readiness := CalculationReadiness{
		MethodCode: code, MethodVersion: ver, ProjectID: project.ID.String(),
		ProjectRevision: project.Revision, ProjectStatus: string(project.Status),
		Conditions: []ReadinessCondition{}, MissingCharacteristics: []string{},
		DataErrors: []string{}, Warnings: []string{}, NextActions: []ReadinessAction{},
		CheckedAt: time.Now().UTC().Format(time.RFC3339),
	}
	req, known := MethodRequirementsFor(code)
	if known {
		copyReq := req
		readiness.Requirements = &copyReq
		readiness.MethodTitle = req.Title
		readiness.Approach = req.Approach
	}

	// counts
	ev, err := readinessEvidenceCounts(ctx, tx, p.TenantID, project.ID)
	if err != nil {
		return readiness, nil, err
	}
	cmp, err := readinessComparableCounts(ctx, tx, p.TenantID, project.ID)
	if err != nil {
		return readiness, nil, err
	}
	readiness.Counts.Evidence = ev
	readiness.Counts.Comparables = cmp

	// asset
	asset, assetErr := primaryAsset(ctx, tx, p.TenantID, project.ID)
	hasAsset := assetErr == nil
	if assetErr != nil && !errors.Is(assetErr, pgx.ErrNoRows) {
		return readiness, nil, assetErr
	}
	readiness.Counts.Asset = hasAsset
	var assetArea float64
	var assetAreaOK bool
	if hasAsset && asset.AreaM2 != nil {
		assetArea, assetAreaOK = floatFromAny(*asset.AreaM2)
		if assetAreaOK {
			readiness.Counts.AssetAreaM2 = &assetArea
		}
	}

	// 1. status
	statusOK := allowedPreCalculationStatus(project.Status)
	statusDetail := "Текущий этап: " + string(project.Status)
	if !statusOK {
		if project.Status == domain.StatusArchived {
			statusDetail = "Проект в архиве — расчёт недоступен."
		} else {
			statusDetail = "Текущий этап " + string(project.Status) + " не допускает запуск расчёта; вернитесь к рабочему этапу или откройте историю проекта."
		}
	}
	readiness.Conditions = append(readiness.Conditions, makeCondition("project_status", "Этап проекта допускает расчёт", statusOK, true, statusDetail))

	// 2. method
	methodOK := known
	methodDetail := ""
	if !known {
		methodDetail = "Методика " + code + " не найдена в каталоге. Выберите методику на вкладке «Методики»."
		readiness.DataErrors = append(readiness.DataErrors, methodDetail)
	} else if ver != 1 {
		methodOK = false
		methodDetail = fmt.Sprintf("Методика %s поддерживает версию 1, запрошена %d.", code, ver)
		readiness.DataErrors = append(readiness.DataErrors, methodDetail)
	} else {
		methodDetail = req.Title + " (" + code + ", v1)"
	}
	readiness.Conditions = append(readiness.Conditions, makeCondition("method", "Методика выбрана и доступна", methodOK, true, methodDetail))

	// 3. asset
	assetDetail := "Карточка объекта заполнена."
	if !hasAsset {
		assetDetail = "Карточка объекта оценки не заполнена: добавьте объект оценки (характеристики) до расчёта."
	}
	readiness.Conditions = append(readiness.Conditions, makeCondition("object", "Карточка объекта оценки заполнена", hasAsset, true, assetDetail))

	// 4. subject area (только если методика требует)
	if known && req.RequiresSubjectArea {
		areaOK := hasAsset && assetAreaOK && assetArea > 0
		areaDetail := "Площадь объекта оценки: " + strconv.FormatFloat(assetArea, 'f', -1, 64) + " м²."
		if !areaOK {
			areaDetail = "Не указана корректная площадь объекта оценки (area_m2 > 0) — заполните её в карточке объекта."
			readiness.MissingCharacteristics = appendUnique(readiness.MissingCharacteristics, "Площадь объекта оценки, м²")
		}
		readiness.Conditions = append(readiness.Conditions, makeCondition("subject_area", "Площадь объекта оценки указана", areaOK, true, areaDetail))
	}

	// 5. evidence review completeness. Факты не входят во вход расчёта
	// (valuation получает asset/comparables/parameters), поэтому
	// нерассмотренные факты — предупреждение, а не блокер расчёта: их можно
	// утвердить до формирования отчёта. Это соответствует принципу
	// независимых требований методик и не создаёт искусственных препятствий.
	factsOK := ev.Pending == 0
	factsDetail := fmt.Sprintf("Утверждено фактов: %d; нерассмотренных нет.", ev.Approved)
	if !factsOK {
		factsDetail = fmt.Sprintf("Есть нерассмотренные факты: %d (предложено %d, конфликтов %d). Они не входят в расчёт; утвердите или отклоните их до формирования отчёта.", ev.Pending, ev.Proposed, ev.Conflict)
	}
	readiness.Conditions = append(readiness.Conditions, makeCondition("facts_reviewed", "Факты рассмотрены (не блокирует расчёт)", factsOK, false, factsDetail))

	// 6. method parameters
	missing := missingMethodParams(code, params)
	paramsOK := len(missing) == 0
	paramsDetail := "Параметры методики заполнены."
	if !paramsOK {
		labels := make([]string, 0, len(missing))
		for _, m := range missing {
			labels = append(labels, ParamLabel(m))
			readiness.MissingCharacteristics = appendUnique(readiness.MissingCharacteristics, ParamLabel(m))
		}
		paramsDetail = "Не заполнены параметры методики: " + strings.Join(labels, ", ") + ". Заполните их в параметрах расчёта (вкладка «Расчёты»)."
	}
	readiness.Conditions = append(readiness.Conditions, makeCondition("method_parameters", "Параметры методики заполнены", paramsOK, true, paramsDetail))

	// 7. comparables requirement
	cmpRequired, minCmp, cmpRule := comparablesRequirement(code, params)
	if known {
		cmp.Required, cmp.Min = boolInt(cmpRequired), minCmp
		readiness.Counts.Comparables = cmp
	}
	cmpOK := true
	cmpDetail := ""
	if cmpRequired {
		cmpOK = cmp.Approved >= minCmp
		if cmpOK {
			cmpDetail = fmt.Sprintf("Утверждено аналогов: %d (требуется ≥%d).", cmp.Approved, minCmp)
			if cmp.Proposed+cmp.Selected > 0 {
				cmpDetail += fmt.Sprintf(" Нерассмотренных кандидатов: %d — они не войдут в расчёт; кнопка «Завершить подбор» переведёт их в «не использован».", cmp.Proposed+cmp.Selected)
			}
		} else {
			cmpDetail = fmt.Sprintf("Недостаточно утверждённых аналогов: %d, требуется ≥%d. Причина: %s. Утвердите подходящие аналоги или выберите методику без аналогов.", cmp.Approved, minCmp, cmpRule)
		}
	} else {
		cmpDetail = "Методика не требует объектов-аналогов: " + cmpRule
	}
	readiness.Conditions = append(readiness.Conditions, makeCondition("comparables_required", "Достаточно утверждённых аналогов", cmpOK, true, cmpDetail))

	// 8. data quality of approved comparables (price/area > 0)
	if cmpRequired && cmp.Approved > 0 {
		invalid := 0
		rows, err := tx.Query(ctx, `SELECT snapshot FROM comparable_snapshots
			WHERE tenant_id = $1 AND project_id = $2 AND status = 'approved'`, p.TenantID, project.ID)
		if err != nil {
			return readiness, nil, err
		}
		for rows.Next() {
			var raw []byte
			if err := rows.Scan(&raw); err != nil {
				rows.Close()
				return readiness, nil, err
			}
			var snap map[string]any
			decodeJSON(raw, &snap)
			if _, _, ok := comparableSnapshotValid(snap); !ok {
				invalid++
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return readiness, nil, err
		}
		qualityOK := invalid == 0
		qualityDetail := "У всех утверждённых аналогов заполнены цена и площадь > 0."
		if !qualityOK {
			qualityDetail = fmt.Sprintf("У %d утверждённых аналогов отсутствует/некорректна цена или площадь — исправьте выборку (такие строки не должны участвовать в расчёте).", invalid)
			readiness.DataErrors = append(readiness.DataErrors, qualityDetail)
		}
		readiness.Conditions = append(readiness.Conditions, makeCondition("comparables_quality", "Утверждённые аналоги пригодны для расчёта", qualityOK, true, qualityDetail))
	}

	// 9. build input for valuation validation
	var input map[string]any
	if known && ver == 1 && hasAsset {
		in, err := buildCalculationInput(ctx, tx, p.TenantID, project, code, ver, params)
		if err != nil {
			readiness.DataErrors = append(readiness.DataErrors, "Не удалось подготовить вход расчёта: "+err.Error())
		} else {
			input = in
		}
	}

	// warnings
	if known {
		readiness.Warnings = append(readiness.Warnings, "Методика "+req.Title+" имеет статус review_status=requires_expert_review: результат требует экспертной проверки методики.")
		if cmpRequired && cmp.Approved > 0 && cmp.Approved < 3 {
			readiness.Warnings = append(readiness.Warnings, fmt.Sprintf("Утверждено аналогов: %d. Методика допускает ≥%d, но для устойчивости выборки рекомендуется проверить несколько аналогов.", cmp.Approved, minCmp))
		}
		if cmpRequired && cmp.Proposed+cmp.Selected > 0 {
			readiness.Warnings = append(readiness.Warnings, fmt.Sprintf("Нерассмотренных кандидатов: %d. Они не блокируют расчёт и не входят в него; завершите подбор, чтобы зафиксировать их как «не использован».", cmp.Proposed+cmp.Selected))
		}
		if ev.Pending > 0 {
			readiness.Warnings = append(readiness.Warnings, fmt.Sprintf("Нерассмотренных фактов: %d. Они не входят в расчёт, но должны быть утверждены или отклонены до формирования отчёта.", ev.Pending))
		}
		if !cmpRequired && cmp.Total > 0 {
			readiness.Warnings = append(readiness.Warnings, "В проекте есть аналоги, но выбранная методика их не использует; они не влияют на расчёт.")
		}
		if hasAsset {
			if asset.Lat == nil || asset.Lon == nil {
				readiness.Warnings = append(readiness.Warnings, "У объекта оценки нет координат — географическое сходство аналогов будет недоступно.")
			}
			if !assetAreaOK || assetArea <= 0 {
				if code == MethodCost || code == MethodIncome || code == MethodCombined {
					readiness.Warnings = append(readiness.Warnings, "У объекта оценки не указана площадь — для затратного/доходного подхода используйте явные параметры income.area_m2 / cost.m.")
				}
			}
		}
		for _, lim := range req.Limitations {
			readiness.Warnings = append(readiness.Warnings, "Ограничение методики: "+lim)
		}
	}

	// next actions from failed blocking conditions
	seen := map[string]bool{}
	for _, c := range readiness.Conditions {
		if !c.OK && c.Blocking && c.Action != "" && !seen[c.Action] {
			seen[c.Action] = true
			readiness.NextActions = append(readiness.NextActions, ReadinessAction{Key: c.Action, Label: c.ActionLabel, Tab: c.ActionTab})
		}
	}
	readiness.Ready = true
	failed := []string{}
	for _, c := range readiness.Conditions {
		if !c.OK && c.Blocking {
			readiness.Ready = false
			failed = append(failed, c.Label)
		}
	}
	if len(readiness.DataErrors) > 0 {
		readiness.Ready = false
	}
	if readiness.Ready {
		readiness.Summary = fmt.Sprintf("Проект готов к расчёту по методике «%s» (v%d).", readiness.MethodTitle, ver)
	} else if len(failed) > 0 {
		readiness.Summary = "Расчёт недоступен: " + strings.Join(failed, "; ") + "."
	} else if len(readiness.DataErrors) > 0 {
		readiness.Summary = "Расчёт недоступен: " + readiness.DataErrors[0]
	} else {
		readiness.Summary = "Расчёт недоступен: проверьте исходные данные."
	}
	_ = cmpRule
	return readiness, input, nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func appendUnique(list []string, v string) []string {
	for _, x := range list {
		if x == v {
			return list
		}
	}
	return append(list, v)
}

// PreviewCalculation — read-only preview/readiness без создания задания.
func (s *Store) PreviewCalculation(ctx context.Context, p Principal, projectID uuid.UUID,
	req ReadinessRequest) (*CalculationPreview, error) {

	var preview *CalculationPreview
	var apiErr error
	err := s.InTenant(ctx, p, func(ctx context.Context, tx pgx.Tx) error {
		project, err := readProject(ctx, tx, p.TenantID, projectID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				apiErr = httpx.NotFound("project_not_found", "Проект не найден")
				return nil
			}
			return err
		}
		params := project.MethodParameters
		if req.Parameters != nil {
			params = mergeMethodParameters(params, req.Parameters)
		}
		code, ver := resolveMethod(project, req.MethodCode, req.MethodVersion)
		readiness, input, err := s.evaluateReadinessCore(ctx, tx, p, project, code, ver, params)
		if err != nil {
			return err
		}
		preview = &CalculationPreview{
			ProjectID: project.ID, ProjectCode: project.Code,
			ProjectRevision: project.Revision, ProjectStatus: string(project.Status),
			Readiness: readiness, Input: input, HasInput: input != nil,
			Parameters: params, MethodCode: code, MethodVersion: ver,
		}
		if input != nil {
			preview.ValuationInput = valuationInput(input)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if apiErr != nil {
		return nil, apiErr
	}
	return preview, nil
}

// ApplyValuationValidation накладывает результат valuation validate на
// readiness: 422 с field_errors превращает поля в missing_characteristics /
// data_errors и снимает ready; предупреждения добавляются.
func ApplyValuationValidation(readiness *CalculationReadiness, valid bool, warnings []string, valErr error) {
	readiness.ValidationPerformed = true
	if valid {
		readiness.Warnings = append(readiness.Warnings, warnings...)
		// Пересчитываем итог: core-условия уже учтены в Ready.
		return
	}
	readiness.Ready = false
	if valErr == nil {
		readiness.ValidationError = "входные данные расчёта не прошли проверку"
		readiness.DataErrors = appendUnique(readiness.DataErrors, readiness.ValidationError)
		return
	}
	var he *httpx.Error
	if errors.As(valErr, &he) {
		readiness.ValidationError = he.Detail
		if readiness.ValidationError == "" {
			readiness.ValidationError = he.Title
		}
		got := 0
		for _, f := range he.Fields {
			got++
			label := ParamLabel(f.Field)
			msg := f.Message
			if msg == "" {
				msg = f.Code
			}
			text := label + ": " + msg
			if f.Field == "subject_area_m2" || strings.HasPrefix(f.Field, "comparable_rows") {
				if strings.HasPrefix(f.Field, "comparable_rows") {
					readiness.DataErrors = appendUnique(readiness.DataErrors, text)
				} else {
					readiness.MissingCharacteristics = appendUnique(readiness.MissingCharacteristics, label)
					readiness.DataErrors = appendUnique(readiness.DataErrors, text)
				}
			} else if strings.HasPrefix(f.Field, "income.") || strings.HasPrefix(f.Field, "cost.") ||
				strings.HasPrefix(f.Field, "weights.") || strings.HasPrefix(f.Field, "applied.") {
				if f.Code == "required" {
					readiness.MissingCharacteristics = appendUnique(readiness.MissingCharacteristics, label)
				}
				readiness.DataErrors = appendUnique(readiness.DataErrors, text)
			} else {
				readiness.DataErrors = appendUnique(readiness.DataErrors, text)
			}
		}
		if got == 0 && readiness.ValidationError != "" {
			readiness.DataErrors = appendUnique(readiness.DataErrors, readiness.ValidationError)
		}
		readiness.DataErrors = sortedStrings(readiness.DataErrors)
		readiness.MissingCharacteristics = sortedStrings(readiness.MissingCharacteristics)
		if got > 0 {
			// отдельное условие, чтобы UI показал блок проверки входов
			detail := "Проверка входных данных не пройдена: " + strings.Join(readiness.DataErrors, "; ")
			readiness.Conditions = append(readiness.Conditions, makeCondition("method_inputs_valid", "Входные данные расчёта корректны", false, true, detail))
		}
	} else {
		readiness.ValidationError = valErr.Error()
		readiness.DataErrors = appendUnique(readiness.DataErrors, "Внешняя проверка входов недоступна: "+readiness.ValidationError)
	}
	if len(readiness.NextActions) == 0 {
		readiness.NextActions = append(readiness.NextActions, ReadinessAction{Key: "calculation", Label: "Проверить параметры расчёта", Tab: "calculation"})
	}
	readiness.Summary = "Расчёт недоступен: " + strings.Join(readiness.DataErrors, "; ")
}

// requireApprovedEvidenceAndComparablesForMethod — проверка для ApproveCalculation:
// для методик без аналогов (cost/income, combined с applied.comp=false) наличие
// утверждённых аналогов не требуется; нерассмотренные кандидаты не блокируют.
func requireApprovedEvidenceAndComparablesForMethod(ctx context.Context, tx pgx.Tx, tenantID, projectID uuid.UUID,
	methodCode string, params map[string]any) error {
	// Факты не входят во вход расчёта и не блокируют его (см. readiness).
	required, min, _ := comparablesRequirement(methodCode, params)
	if !required {
		return nil
	}
	cmp, err := readinessComparableCounts(ctx, tx, tenantID, projectID)
	if err != nil {
		return err
	}
	if cmp.Approved < min {
		if cmp.Approved == 0 {
			return httpx.Conflict("comparables_not_approved", "Нет утверждённых аналогов, а методика требует их наличия")
		}
		return httpx.Conflict("insufficient_comparables",
			fmt.Sprintf("Утверждённых аналогов недостаточно: %d, требуется ≥%d", cmp.Approved, min))
	}
	return nil
}

// methodParamsFromRequestInput извлекает parameters из снимка расчёта.
func methodParamsFromRequestInput(input map[string]any) map[string]any {
	if input == nil {
		return map[string]any{}
	}
	if p, ok := input["parameters"].(map[string]any); ok {
		return p
	}
	return map[string]any{}
}

var _ = sort.Strings
