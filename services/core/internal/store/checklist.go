package store

import (
	"context"
	"strconv"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// ChecklistItem — пункт готовности проекта к отчёту.
type ChecklistItem struct {
	Code     string `json:"code"`
	Title    string `json:"title"`
	Done     bool   `json:"done"`
	Required bool   `json:"required"`
	Hint     string `json:"hint"`
}

// Checklist — «готовность к отчёту» (legacy CTL-09/INT-01): вычисляется по
// данным проекта, а не выставляется вручную, поэтому не может разойтись с
// фактическим состоянием.
type Checklist struct {
	ProjectID        uuid.UUID       `json:"project_id"`
	Revision         int             `json:"revision"`
	Status           string          `json:"status"`
	Percent          int             `json:"percent"`
	Done             int             `json:"done"`
	Total            int             `json:"total"`
	ReadyForFinalize bool            `json:"ready_for_finalize"`
	Items            []ChecklistItem `json:"items"`
}

// ProjectChecklist считает готовность проекта к отчёту для текущей ревизии.
func (s *Store) ProjectChecklist(ctx context.Context, p Principal, projectID uuid.UUID, meta RequestMeta) (*Checklist, error) {
	var result *Checklist
	err := s.WithProject(ctx, p, projectID, "project.checklist_viewed", meta,
		func(ctx context.Context, tx pgx.Tx, project *Project) error {
			var (
				hasAssignment, hasAsset                  bool
				evidenceApproved, evidencePending        int
				comparablesApproved, comparablesProposed int
				hasCalculation, hasDraft                 bool
				validationStatus                         string
				hasReport                                bool
			)
			err := tx.QueryRow(ctx, `
				SELECT
					EXISTS (SELECT 1 FROM assignments WHERE tenant_id = $1 AND project_id = $2
					        AND purpose <> '' AND value_type <> '' AND valuation_date IS NOT NULL),
					EXISTS (SELECT 1 FROM assets WHERE tenant_id = $1 AND project_id = $2
					        AND (area_m2 IS NOT NULL OR address <> '')),
					(SELECT count(*) FROM evidence WHERE tenant_id = $1 AND project_id = $2 AND review_status = 'approved'),
					(SELECT count(*) FROM evidence WHERE tenant_id = $1 AND project_id = $2 AND review_status IN ('proposed','conflict')),
					(SELECT count(*) FROM comparable_snapshots WHERE tenant_id = $1 AND project_id = $2 AND status = 'approved'),
					(SELECT count(*) FROM comparable_snapshots WHERE tenant_id = $1 AND project_id = $2 AND status = 'proposed'),
					EXISTS (SELECT 1 FROM calculations WHERE tenant_id = $1 AND project_id = $2
					        AND revision = $3 AND status = 'approved'),
					EXISTS (SELECT 1 FROM drafts WHERE tenant_id = $1 AND project_id = $2 AND revision = $3),
					coalesce((SELECT v.status FROM validations v
					          JOIN drafts d ON d.id = v.draft_id
					          WHERE v.tenant_id = $1 AND v.project_id = $2 AND d.revision = $3
					          ORDER BY v.created_at DESC LIMIT 1), ''),
					EXISTS (SELECT 1 FROM reports WHERE tenant_id = $1 AND project_id = $2
					        AND revision = $3 AND status IN ('ready','rendering'))
				`, p.TenantID, project.ID, project.Revision).Scan(
				&hasAssignment, &hasAsset, &evidenceApproved, &evidencePending,
				&comparablesApproved, &comparablesProposed, &hasCalculation, &hasDraft,
				&validationStatus, &hasReport)
			if err != nil {
				return err
			}
			// Аналоги: требование зависит от выбранной методики. Нерассмотренные
			// кандидаты (proposed/selected) не блокируют готовность к отчёту;
			// для методик без аналогов (cost/income, combined с applied.comp=false)
			// пункт считается выполненным без аналогов.
			methodCode, _ := resolveMethod(project, "", 0)
			cmpRequired, minCmp, cmpRule := comparablesRequirement(methodCode, project.MethodParameters)
			comparablesDone := !cmpRequired || comparablesApproved >= minCmp
			comparablesHint := "Утверждено аналогов: " + strconv.Itoa(comparablesApproved) + " (требуется ≥" + strconv.Itoa(minCmp) + "). Нерассмотренные кандидаты не блокируют: завершите подбор, чтобы отметить их как «не использован»."
			if !cmpRequired {
				comparablesHint = "Выбранная методика не требует аналогов: " + cmpRule + ". Аналоги в отчёт могут быть включены справочно, если утверждены."
			} else if !comparablesDone {
				comparablesHint = "Недостаточно утверждённых аналогов: " + strconv.Itoa(comparablesApproved) + " из " + strconv.Itoa(minCmp) + " минимально требуемых. " + cmpRule
			}

			items := []ChecklistItem{
				{Code: "assignment", Title: "Задание на оценку", Done: hasAssignment, Required: true,
					Hint: "Заполните цель, вид стоимости, дату оценки и заказчика"},
				{Code: "asset", Title: "Объект оценки", Done: hasAsset, Required: true,
					Hint: "Укажите адрес и площадь объекта"},
				{Code: "evidence", Title: "Факты утверждены",
					Done: evidenceApproved > 0 && evidencePending == 0, Required: true,
					Hint: "Нужен хотя бы один факт; конфликты и предложения должны быть рассмотрены"},
				{Code: "comparables", Title: "Аналоги для методики достаточны",
					Done: comparablesDone, Required: true,
					Hint: comparablesHint},
				{Code: "calculation", Title: "Расчёт утверждён", Done: hasCalculation, Required: true,
					Hint: "Выполните расчёт по методике и утвердите его"},
				{Code: "draft", Title: "Черновик отчёта готов", Done: hasDraft, Required: true,
					Hint: "Сгенерируйте черновик или загрузите свой текст"},
				{Code: "validation", Title: "Проверка пройдена",
					Done:     validationStatus == "passed" || validationStatus == "warnings",
					Required: true, Hint: "Запустите проверку: ошибки блокируют финализацию"},
				{Code: "report", Title: "Отчёт сформирован", Done: hasReport, Required: false,
					Hint: "Появится после финализации ревизии"},
			}
			done, total, requiredDone, requiredTotal := 0, len(items), 0, 0
			for _, item := range items {
				if item.Done {
					done++
				}
				if item.Required {
					requiredTotal++
					if item.Done {
						requiredDone++
					}
				}
			}
			percent := 0
			if total > 0 {
				percent = done * 100 / total
			}
			result = &Checklist{
				ProjectID: project.ID, Revision: project.Revision, Status: string(project.Status),
				Percent: percent, Done: done, Total: total,
				ReadyForFinalize: requiredDone == requiredTotal,
				Items:            items,
			}
			return nil
		})
	if err != nil {
		return nil, err
	}
	return result, nil
}
