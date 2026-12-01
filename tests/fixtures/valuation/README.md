# Fixtures: valuation

Входные снимки и эталонные значения для golden-тестов сервиса `services/valuation`.
Числа перенесены из существующих данных без изменений; ничего не подгонялось под
расчёт (см. `docs/architecture/VALUATION_METHODS.md`).

| Файл | Что содержит | Источник |
|---|---|---|
| `seed-input.json` | полный снимок входа: площадь объекта, веса/applied, 3 расчётные строки, доходный подход с 3 арендными аналогами, параметры НЦС | `backend/seed/initial-data.json:1055-1161` (`calculation`) |
| `seed-approaches-demo.json` | статические демо-значения: `approaches` (comp 23 200 000 / cost 28 578 000), `valuation_results` (23 840 000, 22 600 000–25 100 000) | `backend/seed/initial-data.json:416-445` |

## Важно

`seed-approaches-demo.json` — **не эталон расчёта**. Числа `23 200 000`, `28 578 000`,
`23 840 000` формулами существующего кода не воспроизводятся; они зафиксированы как
демонстрационные значения и используются тестами
`TestDemoSeedValuesAreNotReproducible` / `TestDemoValueReachableOnlyWithNonSeedWeights`,
чтобы расхождение было видно и не «исправлялось» молча.

`seed-input.json` — рабочий эталон: на нём golden-тесты дают
`comp = 25 640 792`, `income = 13 093 461`, `cost = 28 577 982`,
`combined 60/10/30 = 25 267 216` (117 741 ₽/м²).

## Формат полей

- деньги, площади, проценты, коэффициенты — **строками** decimal (`"214.6"`), как требует
  контракт API;
- имена полей — snake_case контракта (`subject_area_m2`, `rent_per_m2_month`,
  `adj_torg_pct`, …), а не camelCase исходного UI;
- ссылки на источники (`path:line`) — в `docs/audit/VALUATION_FORMULAS.md` и
  `docs/architecture/VALUATION_METHODS.md`.
