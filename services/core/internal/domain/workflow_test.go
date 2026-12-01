package domain

import "testing"

func TestCanTransitionMainFlow(t *testing.T) {
	flow := []Status{
		StatusDraft, StatusEvidenceReview, StatusComparableReview, StatusCalculating,
		StatusCalculationReview, StatusDrafting, StatusValidating, StatusReportReview,
		StatusFinalizing, StatusFinalized,
	}
	for i := 0; i+1 < len(flow); i++ {
		if !CanTransition(flow[i], flow[i+1]) {
			t.Fatalf("основной переход %s → %s должен быть разрешён", flow[i], flow[i+1])
		}
	}
	// Нельзя перескочить этап.
	if CanTransition(StatusDraft, StatusCalculating) {
		t.Fatal("переход DRAFT → CALCULATING не должен быть разрешён")
	}
	if CanTransition(StatusDraft, StatusFinalized) {
		t.Fatal("переход DRAFT → FINALIZED не должен быть разрешён")
	}
}

func TestTransitionsReturnPaths(t *testing.T) {
	returns := [][2]Status{
		{StatusValidating, StatusDrafting},
		{StatusReportReview, StatusDrafting},
		{StatusEvidenceReview, StatusDraft},
		{StatusComparableReview, StatusEvidenceReview},
		{StatusCalculating, StatusComparableReview},
		{StatusCalculationReview, StatusCalculating},
		{StatusDrafting, StatusCalculationReview},
		{StatusFinalizing, StatusReportReview},
	}
	for _, pair := range returns {
		if !CanTransition(pair[0], pair[1]) {
			t.Fatalf("возврат %s → %s должен быть разрешён", pair[0], pair[1])
		}
	}
}

func TestArchiveTransitions(t *testing.T) {
	for _, status := range []Status{
		StatusDraft, StatusEvidenceReview, StatusComparableReview, StatusCalculating,
		StatusCalculationReview, StatusDrafting, StatusValidating, StatusReportReview,
		StatusFinalizing, StatusFinalized,
	} {
		if !CanTransition(status, StatusArchived) {
			t.Fatalf("архивирование из %s должно быть разрешено", status)
		}
	}
	if CanTransition(StatusArchived, StatusDraft) {
		t.Fatal("из ARCHIVED нельзя перейти в DRAFT обычным переходом")
	}
	if CanTransition(StatusDraft, StatusDraft) {
		t.Fatal("переход в тот же статус не является переходом")
	}
}

func TestCheckTransitionErrors(t *testing.T) {
	err := CheckTransition(StatusDraft, StatusFinalized)
	if err == nil {
		t.Fatal("ожидалась ошибка запрещённого перехода")
	}
	var invalid *ErrInvalidTransition
	if !asErr(err, &invalid) {
		t.Fatalf("ожидался ErrInvalidTransition, получено %T", err)
	}
	if invalid.From != StatusDraft || invalid.To != StatusFinalized {
		t.Fatalf("неверные поля ошибки: %+v", invalid)
	}
	if err := CheckTransition(StatusDraft, StatusEvidenceReview); err != nil {
		t.Fatalf("разрешённый переход вернул ошибку: %v", err)
	}
	if err := CheckTransition("UNKNOWN", StatusDraft); err == nil {
		t.Fatal("неизвестный статус должен отклоняться")
	}
}

func TestStageMapping(t *testing.T) {
	cases := map[Status]string{
		StatusDraft:             "draft",
		StatusEvidenceReview:    "evidence",
		StatusComparableReview:  "comparables",
		StatusCalculating:       "calculation",
		StatusCalculationReview: "calculation",
		StatusDrafting:          "drafting",
		StatusValidating:        "validation",
		StatusReportReview:      "report_review",
		StatusFinalizing:        "finalizing",
		StatusFinalized:         "finalized",
		StatusArchived:          "archived",
	}
	for status, want := range cases {
		if got := Stage(status); got != want {
			t.Fatalf("Stage(%s) = %q, ожидалось %q", status, got, want)
		}
	}
}

func TestAllStatusesAreValid(t *testing.T) {
	for _, status := range AllStatuses {
		if !ValidStatus(status) {
			t.Fatalf("статус %s отсутствует в таблице переходов", status)
		}
	}
	if len(AllStatuses) != 10 {
		t.Fatalf("основной сценарий должен содержать 10 статусов, получено %d", len(AllStatuses))
	}
}

func TestAllowedNextReturnsCopy(t *testing.T) {
	next := AllowedNext(StatusDraft)
	if len(next) == 0 {
		t.Fatal("у DRAFT должны быть разрешённые переходы")
	}
	next[0] = StatusFinalized
	again := AllowedNext(StatusDraft)
	if again[0] == StatusFinalized {
		t.Fatal("AllowedNext не должен отдавать внутренний слайс")
	}
}

func asErr[T error](err error, target *T) bool {
	v, ok := err.(T)
	if ok {
		*target = v
	}
	return ok
}
