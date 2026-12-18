package methodology

import (
	"fmt"
	"net/http"

	"ocenka/services/valuation/internal/ncs"
)

// Engine — вычислитель методик. Не зависит от БД и HTTP.
type Engine struct {
	catalog *Catalog
	tables  *ncs.Set
}

// NewEngine создаёт вычислитель с каталогом по умолчанию и встроенными НЦС.
func NewEngine() (*Engine, error) {
	cat, err := DefaultCatalog()
	if err != nil {
		return nil, err
	}
	tables, err := ncs.Load()
	if err != nil {
		return nil, err
	}
	return &Engine{catalog: cat, tables: tables}, nil
}

// NewEngineWith собирает вычислитель из готовых частей (используется в тестах).
func NewEngineWith(cat *Catalog, tables *ncs.Set) *Engine {
	return &Engine{catalog: cat, tables: tables}
}

// Catalog возвращает каталог методик.
func (e *Engine) Catalog() *Catalog { return e.catalog }

// Tables возвращает таблицы НЦС.
func (e *Engine) Tables() *ncs.Set { return e.tables }

// ResolveVersion выбирает версию методики: 0 — активная (единственная) версия.
func (e *Engine) ResolveVersion(methodCode string, version int) (Definition, *Fault) {
	def, ok := e.catalog.Lookup(methodCode)
	if !ok {
		return Definition{}, &Fault{
			Kind:   KindNotFound,
			Code:   "method_not_found",
			Detail: fmt.Sprintf("методика %q не найдена в каталоге", methodCode),
		}
	}
	if version == 0 {
		return def, nil
	}
	if version != def.Version {
		return Definition{}, &Fault{
			Kind: KindUnsupported,
			Code: "unsupported_method_version",
			Detail: fmt.Sprintf("методика %q поддерживает версию %d, запрошена %d",
				methodCode, def.Version, version),
			Fields: []FieldError{{
				Field:   "method_version",
				Code:    "unsupported_method_version",
				Message: fmt.Sprintf("доступна версия %d", def.Version),
			}},
		}
	}
	return def, nil
}

// Compute выполняет расчёт по снимку входа. Возвращает результат, шаги и
// предупреждения; любые некорректные данные — *Fault, а не молчаливый ноль.
func (e *Engine) Compute(methodCode string, version int, in Input) (*Outcome, error) {
	def, fault := e.ResolveVersion(methodCode, version)
	if fault != nil {
		return nil, fault
	}

	rec := &stepRecorder{}
	var res *Result
	switch def.Code {
	case MethodComparative:
		r, f := e.computeComparative(in, "", rec)
		if f != nil {
			return nil, f
		}
		res = r
	case MethodIncome:
		r, f := e.computeIncome(in, "", rec)
		if f != nil {
			return nil, f
		}
		res = r
	case MethodCost:
		r, f := e.computeCost(in, "", rec)
		if f != nil {
			return nil, f
		}
		res = r
	case MethodCombined:
		r, f := e.computeCombined(in, "", rec)
		if f != nil {
			return nil, f
		}
		res = r
	default:
		return nil, &Fault{Kind: KindUnsupported, Code: "method_not_implemented",
			Detail: "для методики " + def.Code + " нет реализации в этой версии сервиса"}
	}

	out := &Outcome{Result: *res, Steps: rec.all()}
	if err := finalize(out); err != nil {
		return nil, fmt.Errorf("finalize calculation result: %w", err)
	}
	return out, nil
}

// Validate проверяет вход методики без сохранения расчёта и без побочных
// действий: резолвит версию и прогоняет тот же Compute (он же валидирует
// снимок), но не хеширует вход и не обращается к хранилищу. Возвращает
// разрешённую версию, предупреждения расчёта (например, об исключённых
// подходах) и ошибку: *Fault для некорректного входа/неизвестной методики
// либо внутреннюю ошибку. Формулы и результат существующих расчётов не меняются.
func (e *Engine) Validate(methodCode string, version int, in Input) (Definition, []string, error) {
	def, fault := e.ResolveVersion(methodCode, version)
	if fault != nil {
		return Definition{}, nil, fault
	}
	outcome, err := e.Compute(def.Code, def.Version, in)
	if err != nil {
		return def, nil, err
	}
	warnings := outcome.Result.Warnings
	if warnings == nil {
		warnings = []string{}
	}
	return def, warnings, nil
}

// FaultStatus отображает вид доменной ошибки в HTTP-статус.
func FaultStatus(f *Fault) int {
	switch f.Kind {
	case KindNotFound:
		return http.StatusNotFound
	case KindConflict:
		return http.StatusConflict
	case KindUnsupported, KindValidation:
		return http.StatusUnprocessableEntity
	default:
		return http.StatusBadRequest
	}
}
