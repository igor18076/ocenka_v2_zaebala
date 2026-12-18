# Valuation Service — методики, формулы и правила воспроизводимости

**Сервис:** `services/valuation` (Go, внутренний порт 8084, БД `ocenka_valuation`).
**Статус методик:** `requires_expert_review` — формулы перенесены 1:1 из существующего
приложения, **соответствие нормативам не утверждается**. Это перенос математики
существующей системы, а не новая методика оценки.

Источник истины по формулам: `docs/audit/VALUATION_FORMULAS.md` (извлечён из кода с
цитатами и `path:line`). Все ссылки ниже указывают на существующий код
(`ui_kits/ocenka-app-v2/*`, `backend/seed/*`) и на этот аудит.

---

## 1. Каталог методик (version 1)

| Код | Подход | Что считает | Источник формулы |
|---|---|---|---|
| `comparative.real_estate.v1` | comparative | стоимость по скорректированным ценам аналогов | `CalcScreenV2.jsx:175-182`; аудит §3 |
| `income.real_estate.v1` | income | прямая капитализация NOI | `CalcScreenV2.jsx:183-189`; аудит §4 |
| `cost.real_estate.ncs.v1` | cost | затратный по НЦС | `CalcScreenV2.jsx:190-193`; аудит §5 |
| `combined.real_estate.v1` | combined | согласование подходов по весам | `CalcScreenV2.jsx:194-196`; аудит §6 |

Каждая версия неизменяема: `method_versions.spec` (JSONB) + `checksum` = sha256
канонического JSON спецификации. Команда `valuation migrate` синхронизирует каталог из
кода и **падает**, если `checksum` уже сохранённой версии отличается. Изменение формулы
требует новой версии методики, иначе выпущенные расчёты нельзя воспроизвести.

Спецификация версии (`GET /internal/v1/methods/{code}`) содержит: формулу, входные поля
с единицами, правило округления, ограничения, известное legacy-поведение, ссылки
`path:line` и `review_status`.

---

## 2. Сравнительный подход

Формула (`CalcScreenV2.jsx:175-182`), перенесена буквально:

```
C_comp = round( S × Σ_i [ (P_i / A_i) × (1 + (adjTorg_i + adjLoc_i + adjRep_i + adjFlr_i)/100)
                          × max(0, w_i) / Σ_j max(0, w_j) ] )
```

| Символ | Поле снимка | Единица | Источник |
|---|---|---|---|
| `S` | `subject_area_m2` | м² | `CalcScreenV2.jsx:90`, `:181` |
| `P_i` | `comparable_rows[].price` | ₽ | `initial-data.json:1067-1104` |
| `A_i` | `comparable_rows[].area_m2` | м² | там же |
| `w_i` | `comparable_rows[].weight` | доли или % (нормируется) | `CalcScreenV2.jsx:177` |
| `adjTorg` | `adj_torg_pct` | % | `:179`, `:275` |
| `adjLoc` | `adj_loc_pct` | % | `:179` |
| `adjRep` | `adj_rep_pct` | % | `:179` |
| `adjFlr` | `adj_flr_pct` | % | `:179` |

Свойства, сохранённые **точно**:

1. Поправки **складываются алгебраически** и применяются **одним** множителем
   `1 + Σ/100`. Это не последовательное перемножение `(1+t)(1+l)(1+r)(1+f)`.
2. Веса нормируются на **сумму положительных весов** валидных строк (не на 100 и не на
   число строк). Поэтому доли `0.4/0.25/0.35` и проценты `40/25/35` дают один результат.
3. Строки с `price = 0` или `area = 0` **исключаются** из числителя и из `Σw` — как в
   legacy (`:176`), но с предупреждением `row_excluded` (в legacy это было молча).
4. Округление **одно**, в самом конце: `Math.round(Σ × S)` до целых рублей.
   Промежуточные `P_i/A_i`, множитель и вклад не округляются.
5. При `Σw = 0` стоимость = `0` (legacy: делитель `|| 1`, числитель 0) — с
   предупреждением `weights_sum_zero`.

Производные величины экрана (`display_legacy` в результате) сохранены только для сверки
витрины: `price_per_m2_rounded`, `after_torg_rounded`, `factor_display_4dp` (в legacy он
**без** `adjTorg`!), `corrected_price_per_m2_rounded`, `weight_share_pct_rounded`,
`avg_corrected_price_per_m2_rounded` (обе карточки «Медиана» и «Средняя» в legacy
показывают среднее — дефект не исправлялся, но и не выдаётся за медиану).

## 3. Доходный подход

Формула (`CalcScreenV2.jsx:183-189`):

```
PGI  = A × R × 12
NOI  = PGI × (1 − vacancy/100) × (1 − opex/100)
C    = max(0, round(NOI / (cap/100)))      при cap > 0
C    = 0                                    при cap = 0   (legacy, без Infinity/NaN)
```

| Поле | Смысл | Единица | Источник |
|---|---|---|---|
| `income.area_m2` | площадь для PGI | м² | `initial-data.json:1105-1148` |
| `income.rent_per_m2_month` | рыночная арендная ставка | ₽/м²/мес | там же |
| `income.vacancy_pct` | недозагрузка | % | там же |
| `income.opex_pct` | операционные расходы (от EGI) | % | там же |
| `income.cap_rate_pct` | ставка капитализации | % | там же |

- Проценты применяются **последовательно мультипликативно**: расходы считаются от EGI,
  а не от PGI.
- **Чего нет** (и не добавлено): дисконтирование, прогнозный период, терминальная
  стоимость, налоги (НДС/имущество/прибыль), CAPEX/амортизация, страховка. В исходном
  коде таких полей нет (аудит §4.2, §9).
- `display_legacy` повторяет округления KPI-карточек (`:368-370`: PGI → EGI → NOI с
  округлением на каждом шаге). В формулу идёт **неокруглённый** NOI; при расхождении
  выдаётся предупреждение `legacy_kpi_rounding`.
- Ставка по арендным аналогам (`:103-109`):

  ```
  R_analog = round( Σ_i [ rentPerM2_i × (1 + (adjLoc_i + adjCond_i)/100) × w_i / Σw ] )
  ```

  Она **не подставляется** в `income.rent_per_m2_month` автоматически: в legacy это
  делает кнопка «Применить ставку» (`:410`). Если аналоги переданы и `R_analog` не
  равен `rent`, сервис возвращает `rent_analog_rate` в `intermediates` и предупреждение
  `rent_analog_rate_not_applied`.

## 4. Затратный подход (НЦС)

Формула (`CalcScreenV2.jsx:190-193`; та же формула в подсказке UI `:484`):

```
C_cost = max(0, round( (N × M × Kper × Kreg × Kzon × Kseis × Kf + Zd) × Kind × (1 + VAT/100) ))
```

| Параметр | Поле | Единица | Дефолт (legacy `:112`) |
|---|---|---|---|
| `N` | `cost.n` | ₽/м² | — (обязателен) |
| `M` | `cost.m` | м² | — (обязателен) |
| `Kper` | `cost.k_per` | коэффициент | `1` |
| `Kreg` | `cost.k_reg` | коэффициент | `1` |
| `Kzon` | `cost.k_zon` | коэффициент | `1` |
| `Kseis` | `cost.k_seis` | коэффициент | `1` |
| `Kf` | `cost.k_f` | коэффициент | `1` |
| `Zd` | `cost.zd` | ₽ | `0` |
| `Kind` | `cost.k_ind` | коэффициент | `1` |
| `VAT` | `cost.vat_pct` | % | `20` |
| `rateCode` | `cost.rate_code` | код | `01-02-001-01` (информативно) |

Порядок операций жёсткий: коэффициенты умножаются на базу **до** добавления `Zd`,
индекс-дефлятор — **после** `Zd`, НДС накручивается последним на всё вместе. `Zd` —
абсолютные рубли и коэффициентами не индексируется. Округление одно — в конце.

`display_legacy` повторяет разбивку экрана (`:460-465`, округление на каждом шаге);
если она расходится с формулой на 1–2 ₽, выдаётся `legacy_breakdown_rounding`.

### 4.1. Таблицы НЦС

`backend/seed/ncs-tables.json` (6 таблиц) встроен в сервис без изменений
(`services/valuation/internal/ncs/data/ncs-tables.json`, sha256 `3b84b5a5…25bd`;
тест `TestEmbeddedCopyMatchesSeedFile` падает при расхождении копии с seed-файлом).

| `targetField` | Таблица | Строк | Ключ строки | Значение |
|---|---|---|---|---|
| `kPer` | Коэффициенты перехода от цен базового района | 86 | колонка 0 (субъект РФ) | последняя колонка |
| `kZon` | Коэффициенты ценовых зон | 62 | колонка 0 | последняя колонка |
| `kReg` | Регионально-климатические условия | 137 | колонка 1 («N» в колонке 0) | последняя колонка |
| `n` | Сводная таблица базовых показателей НЦС 2025 (`ncsBaseRates2025`) | 52 | колонка кода расценки (0) | колонка 3 × 1000 |
| `kF` | Снегоборьба (`snowRemovalCoefficient`) | 5 | колонка 0 | последняя колонка |
| `kSeis` | Сейсмичность (`seismicCoefficient`) | 2 | колонка 0 | последняя колонка |

Выбор строки повторяет `applyNcsRow` (`CalcScreenV2.jsx:135-152`): `value × valueMultiplier`
(`|| 1`), `rateCode` из `rateCodeColumn`, мощность `M` из `powerColumn`. Для сводной
таблицы `valueColumn=3`, `valueMultiplier=1000`, `rateCodeColumn=0`, `powerColumn=2`
(`ncs-tables.json:1456-1459`), поэтому код `01-02-001-01` даёт `N = 56,82 × 1000 = 56 820 ₽/м²`
и `M = 1 050 м²` (`ncs-tables.json:1493-1497`).

Числа в таблицах — строки с запятой (`"56,82"`, `"1 050 м²"`), разбираются
`ParseLegacyNumber`, который воспроизводит `parseNcsNumber` (`:128-134`):
убирает пробелы, первую запятую меняет на точку, вырезает всё кроме `[0-9.-]`, берёт
числовой префикс (поведение `parseFloat`). Следствие legacy-дефекта: `parseNcsNumber`
теряет `U+2212` («−4.0%» → `4`); поэтому поправки в снимке разбираются строгим
`numeric.Parse`, который `U+2212` понимает как минус. **Интерполяции между строками нет**
(в исходном коде её нет): используется выбранная строка как есть.

Выбор строк — необязательный раздел `ncs` снимка (`ncs.base_rate.code`,
`ncs.k_per.region`, …). Значение из таблицы имеет приоритет над `cost.*` и фиксируется
предупреждением `ncs_override`. Так же, как клик в UI, выбор базовой расценки
подставляет `N`, `M` и `rateCode`.

### 4.2. Расхождение seed ↔ таблица НЦС (не исправлено)

Seed-затраты: `n = 95 000`, `m = 214.6`, `rateCode = 01-02-001-01`
(`initial-data.json:1149-1161`). Но по таблице расценка `01-02-001-01` — это
`56,82 тыс. ₽/ед.` при мощности `1 050 м²` → `56 820 ₽/м²`. Совпадения нет ни по `N`,
ни по `M`; значения `95 000` в `ncs-tables.json` нет. Источник истины должен определить
эксперт; сервис воспроизводит **оба** сценария и не подменяет один другим:

- seed-параметры (`n = 95 000`, `m = 214.6`, `kF = 1.03`, `Zd = 850 000`, `Kind = 1.09`,
  `VAT = 20`) → **28 577 982 ₽**;
- выбор строки `01-02-001-01` (`N = 56 820`, `M = 1 050`, остальное seed) → **81 489 486 ₽**.

## 5. Согласование подходов и итог

Формула (`CalcScreenV2.jsx:194-196`):

```
wSum  = roundWeight(Σ_k applied_k ? w_k : 0)      // roundWeight = round(clamp(w,0,100)×100)/100
C_итог = wSum = 0 ? 0 : round( Σ_k (applied_k ? C_k × w_k : 0) / wSum )
₽/м²   = round(C_итог / S)
```

- Деление на **фактическую** сумму весов: при `Σw ≠ 100` итог всё равно корректен
  (`CalcScreenV2.jsx:195-196`).
- `Σw = 0` → `0` с предупреждением `zero_weight_sum` (legacy без деления на ноль).
- Веса округляются до 2 знаков (как `roundWeight`, `:28`); каждый вес обязан быть в
  `[0, 100]`, иначе — ошибка (UI «подтягивал» значения, сервер — нет).
- Невключённые подходы **не рассчитываются**: в `components` остаются `applied=false`,
  вес и `value=null`. Legacy показывал их KPI, но на согласование они не влияли.
- **Диапазон стоимости не вычисляется.** В legacy `valuation_results.low/high` —
  статические строки `"22 600 000"` / `"25 100 000"` без формулы (аудит §9). Сервис
  возвращает `range_note` с объяснением и не подставляет числа.

### 5.1. Как получается «23 840 000 ₽» (разбор)

Число есть в seed (`valuation_results.value`, `initial-data.json:444`) вместе с
`approaches`: comp `23 200 000` (вес 60, applied), income `—` (вес 0, off),
cost `28 578 000` (вес 40, applied). Проверено тестами:

| Что считать | Результат |
|---|---|
| формула сравнительного подхода на seed-строках | **25 640 792** |
| формула затратного подхода на seed-параметрах | **28 577 982** |
| согласование 60/10/30 (как `calculation.weights` в seed) | **25 267 216** |
| согласование 60/10 при выключенном затратном | **23 848 316** (Δ 8 316 ₽) |
| согласование 60/40 при выключенном доходном | **26 815 668** |
| наивно: `0.6 × 23 200 000 + 0.4 × 28 578 000` | 25 351 200 |

Вывод: `23 840 000` **не является результатом формулы** ни при seed-весах, ни при
статических значениях `approaches`. Ближайшее воспроизводимое значение при seed-весах —
`23 848 316` (60/10, cost off), разница 8 316 ₽; это гипотеза о происхождении числа, а
не доказательство.

Дополнительно тест `TestDemoValueReachableOnlyWithNonSeedWeights` перебором с шагом
0,01 % устанавливает: **при произвольных весах** `23 840 000` достижимо, например при
`comp = 8,32 %`, `income = 29,02 %`, `cost = 62,66 %`. Но таких весов нет ни в seed
(60/10/30), ни в таблице `approaches` (60/0/40), ни в дефолтах UI — то есть совпадение
достигается только специально подобранным вектором. Поэтому seed-значения оформлены как
отдельная фикстура `tests/fixtures/valuation/seed-approaches-demo.json` («демо-подписи,
не расчёт»), а формулы под них **не подгонялись**.

---

## 6. Деньги, единицы и округление

| Величина | Тип | Единица | Округление |
|---|---|---|---|
| стоимость любого подхода, итог | decimal → ₽ | ₽ | `Math.round` (половина к `+∞`), 0 знаков, **один раз в конце** |
| цена 1 м² | decimal | ₽/м² | `round(value / S)` |
| арендная ставка / ставка по аналогам | decimal | ₽/м²/мес | `round(...)` |
| деление | decimal | — | 24 знака после запятой (`DivisionPrecision = 24`) |
| `output` шага расчёта | decimal | по шагу | 6 знаков (`StepScale = 6`) — для сверки шагов |
| веса подходов | decimal | % | `round(w×100)/100` (2 знака, как `roundWeight`) |
| поправки, проценты | decimal | % | не округляются до финального результата |

Правило округления публикуется в каждом результате (`result.rounding`):
`mode = half_up_ties_towards_positive_infinity`, `scale = 0`, `division_precision = 24`.
`Math.round(-0.5) = 0`, `Math.round(-1.5) = -1` воспроизведены (`numeric.JSRound`).

Валюта — только `RUB`; другая валюта → ошибка `unsupported_currency` (несовместимые
единицы). `float64` для денег не используется (только для метрик/логов).

---

## 7. Воспроизводимость

- `input_hash = sha256(канонический JSON снимка входа)`. Канонизация: типизированная
  структура → `encoding/json` (поля в фиксированном порядке, map-ключи сортируются),
  decimal — канонической строкой без хвостовых нулей. **Порядок ключей во входном JSON
  не влияет**, порядок элементов массивов — влияет.
- `method_code` + `method_version` в хеш не входят: один снимок можно пересчитать другой
  методикой. Идемпотентность расчёта — `(tenant_id, method_code, method_version, input_hash)`.
- `result_hash = sha256(канонического JSON результата)` без самого `result_hash` и без
  длительности/времени. Одинаковые вход и версия → одинаковый `result_hash` и одинаковый
  список шагов (тест `TestDeterminism`).
- `calculation_steps`: `step_no`, `code`, `label`, `formula`, `inputs` (map строк),
  `output`, `unit`, `note` — полный проверяемый след расчёта.
- `POST /internal/v1/calculations/verify` пересчитывает сохранённый снимок и сравнивает
  `result_hash`, стоимость, цену за 1 м², сумму весов, компоненты и `output` шагов;
  результат **не перезаписывается**.
- `POST /internal/v1/validate` проверяет готовность входа к расчёту тем же резолвингом
  версии и `Engine.Compute` (включая `*Fault` с `field_errors`), но ничего не сохраняет:
  ни расчёта, ни снимка входа, ни шагов, ни событий. Ответ 200 — `valid: true`,
  `method_code`, `method_version` и `warnings` расчёта; неизвестная методика — 404,
  неподдерживаемая версия и невалидный вход — 422.

---

## 8. API

| Метод | Путь | Назначение |
|---|---|---|
| GET | `/internal/v1/methods` | каталог методик с версиями и спецификациями |
| GET | `/internal/v1/methods/{code}` | одна методика |
| POST | `/internal/v1/calculations` | синхронный расчёт; 201 — создан, 200 — идемпотентный повтор (`X-Idempotent-Replay: true`) |
| GET | `/internal/v1/calculations/{id}` | сохранённый расчёт с шагами |
| POST | `/internal/v1/calculations/verify` | пересчёт и сверка |
| POST | `/internal/v1/validate` | проверка готовности входа без сохранения расчёта; 200 с `warnings`, 404/422 — `*Fault` |
| GET | `/internal/v1/ncs/tables` | метаданные 6 таблиц НЦС |
| GET | `/internal/v1/ncs/tables/{tableID}` | таблица НЦС целиком |

Аутентификация: `Authorization: Bearer $INTERNAL_SERVICE_TOKEN` + `X-Tenant-Id`,
`X-Permissions` (для расчёта нужно `calculation.run`), `X-Caller-Service`, `X-Request-Id`.
Контракт: `contracts/openapi/internal/valuation.v1.yaml` (проверяется тестом
`TestOpenAPIPathsMatchRouter`). Ошибки — RFC 9457 Problem Details с `code` и
`field_errors[{field,code,message}]`.

Асинхронный путь: очередь `valuation.commands` ← `valuation.requested.v1`
(`calculation_request_id`, `method_code`, `method_version`, `input`) → расчёт →
Transactional Outbox → `valuation.completed.v1` (и `job.failed.v1` при окончательной
ошибке с известным `job_id`). Inbox дедуплицирует `message_id`; повтор не создаёт второй
расчёт и не публикует второе событие. At-least-once, не exactly-once.

---

## 9. Хранение и изоляция

Таблицы: `methods`, `method_versions`, `input_snapshots`, `calculations`,
`calculation_steps`, `outbox`, `inbox` (миграции `services/valuation/migrations/0001..0004`,
встроены через `embed`, применяются `pgdb.Migrate`).

RLS: `input_snapshots`, `calculations`, `calculation_steps` — `ENABLE` + `FORCE ROW LEVEL
SECURITY`, политика `tenant_id = nullif(current_setting('app.tenant_id', true),'')::uuid`.
`outbox`/`inbox` — без RLS: их читает relay вне tenant-транзакции, пользовательских чтений
нет.

Осознанные отличия от `docs/architecture/DATA_OWNERSHIP.md`:

1. `input_snapshots` — `UNIQUE (tenant_id, input_hash)` вместо `UNIQUE (input_hash)`:
   глобальная уникальность при RLS давала бы конфликт вставки у другого тенанта и утечку
   факта существования снимка через код ошибки.
2. `calculation_steps` получила `tenant_id` (в документе его нет) — иначе шаги можно было
   бы читать в обход политики родительского расчёта.
3. `calculations` получила уникальность `(tenant_id, method_code, method_version,
   input_hash)` как ключ идемпотентности; `result_hash` хранится внутри `result` (документ
   `DATA_OWNERSHIP` поля не описывает).
4. `methods.approach` допускает `combined` (в документе перечислены только три подхода);
   согласование — отдельная методика, а не подход.

Требования к runtime-роли `ocenka_valuation`: `SELECT` на `methods`/`method_versions`,
`SELECT/INSERT` на `input_snapshots`, `calculations`, `calculation_steps`, `inbox`,
`SELECT/INSERT/UPDATE` на `outbox`, `USAGE` на последовательность
`calculation_steps_id_seq` (или `USAGE ON ALL SEQUENCES IN SCHEMA`). DDL и сид каталога —
только ролью-владельцем (`MIGRATE_DB_URL`).

---

## 10. Валидация: контролируемые ошибки вместо молчаливых нулей

| Код | Поле (пример) | Условие |
|---|---|---|
| `required` | `subject_area_m2`, `comparable_rows[].price`, `income.area_m2`, `weights.comp` | отсутствует обязательное поле |
| `must_be_positive` | `subject_area_m2`, `cost.m`, `cost.k_f`, `income.area_m2` | `≤ 0` (нулевой знаменатель/мощность) |
| `must_be_non_negative` | `comparable_rows[].price`, `cost.n`, `cost.zd`, `income.rent_per_m2_month` | отрицательное значение |
| `weight_negative` | `comparable_rows[].weight`, `weights.*` | вес `< 0` |
| `weight_out_of_range` | `weights.*` | вес `> 100` |
| `out_of_range` | `income.vacancy_pct`, `income.opex_pct`, `cost.vat_pct` | процент вне `[0, 100]` |
| `invalid_cap_rate` | `income.cap_rate_pct` | ставка `< 0` (`= 0` разрешена legacy-семантикой → 0) |
| `unsupported_currency` | `currency` | валюта не `RUB` |
| `invalid_date` | `valuation_date` | не ISO `YYYY-MM-DD` |
| `ncs_row_not_found` | `ncs.base_rate`, `ncs.k_per` | кода/региона нет в таблице |
| `ncs_table_invalid` | `ncs.*` | `table_id` не соответствует `target_field` |
| `ncs_without_cost` | `ncs` | выбор строк без раздела `cost` |
| `method_not_found` | `method_code` | методики нет в каталоге (404) |
| `unsupported_method_version` | `method_version` | версия не поддерживается (422) |
| `invalid_json` | — | неизвестное поле/битый JSON (400) |

Правила: сумма весов `0` и `cap = 0` — **не** ошибка (это поведение legacy, дающее `0`);
сервис возвращает `0` **и** предупреждение. Строки с нулевой ценой/площадью исключаются с
предупреждением. Отрицательные величины, отсутствующие поля, несовместимые единицы — всегда
ошибка с кодом и полем.

---

## 11. Известные расхождения с legacy (осознанные)

1. **`subjectArea` fallback 214.6** (`CalcScreenV2.jsx:90`) не воспроизводится: нулевая
   или отсутствующая площадь — ошибка, а не подстановка жёстко заданного числа.
2. **Молчаливое исключение строк** с `price/area = 0` заменено на предупреждение
   `row_excluded`; результат тот же.
3. **Непарсящиеся числа**: legacy `toNum` молча давал `0`; сервис возвращает `invalid_json`
   при разборе тела (строгое поле).
4. **Отрицательные проценты/площади/веса**: legacy clamp-ил (`Math.max(0, w)`,
   `Math.max(0, …)`), сервис отклоняет с ошибкой. Исключение — `cap = 0` и `Σw = 0`
   (см. §10).
5. **Дефолты**: сервис не подставляет UI-дефолты `weights = 60/10/30` и
   `applied = все true` — для согласования они обязательны, иначе итог был бы выдуман.
   Дефолты затратного подхода (`k* = 1`, `Zd = 0`, `Kind = 1`, `VAT = 20`) сохранены —
   они записаны в коде (`CalcScreenV2.jsx:112`).
6. **Отчёт (`ReportScreenV2.jsx:46-67`)** имеет отдельную реализацию: доверяет
   `savedCalc.final`, если он есть, и для доходного подхода берёт ставку из арендных
   аналогов, а не `inc.rent` (страницы `:52-56`). Сервис всегда пересчитывает и берёт
   `income.rent_per_m2_month`; расхождение зафиксировано в этом документе и покрыто
   предупреждением `rent_analog_rate_not_applied`. Property-тест паритета с legacy-отчётом
   не заявляется.
7. **KPI-карточки** legacy округляют PGI/EGI/NOI на каждом шаге (`:368-370`) и разбивку
   затратного (`:460-465`); в формулу идут неокруглённые значения. Обе версии сохранены:
   расчёт — в `value`, витрина — в `display_legacy`, расхождение — в предупреждении.
8. **Диапазон стоимости** не вычисляется (нет формулы); `range_note` объясняет это.
9. **`n = 95 000` vs `56 820`** для кода `01-02-001-01` — не разрешено, см. §4.2.
10. **«Медиана 1 м²»** в legacy — фактически среднее; сервис не выдаёт её за медиану.
11. **Глобальная уникальность `input_hash`** заменена на `(tenant, hash)` (см. §9).
12. **Строгая валюта**: legacy не знал валюты вообще; сервис принимает только `RUB`.

---

## 12. Golden-тесты

Все значения получены **выполнением формул** на seed-данных
(`backend/seed/initial-data.json:1055-1161`), `S = 214.6`. Файл входа:
`tests/fixtures/valuation/seed-input.json`; демо-значения:
`tests/fixtures/valuation/seed-approaches-demo.json`.

| # | Вход | Ожидание | Тест |
|---|---|---|---|
| 1 | seed `comparable_rows`, `S = 214.6` | `25 640 792 ₽` | `TestSeedComparativeGolden` |
| 2 | те же строки, все `w = 0` | `0` + `weights_sum_zero` | `TestComparativeEdgeCases` |
| 3 | строка с `price = 0` | исключена, на результат не влияет, `row_excluded` | `TestComparativeEdgeCases` |
| 4 | `adjTorg = -3`, `adjLoc = +3` | множитель ровно `1.00` (не `0.97×1.03`) | `TestSeedComparativeGolden` |
| 5 | seed `income` | `13 093 461 ₽`, PGI `2 060 160`, NOI `1 178 411.52` | `TestSeedIncomeGolden` |
| 6 | `cap = 0` | `0` без `Infinity/NaN` + `cap_rate_zero` | `TestIncomeEdgeCases` |
| 7 | seed `rentAnalogs` | `R = 1 198 ₽/м²/мес` | `TestSeedIncomeGolden` |
| 8 | все веса аренды `0` | `0` + `rent_weights_sum_zero` | `TestIncomeEdgeCases` |
| 9 | seed `cost` | `28 577 982 ₽` | `TestSeedCostGolden` |
| 10 | `vat = 0, zd = 0, kind = 1, коэффициенты 1` | `20 387 000 ₽` (= `N×M`) | `TestCostEdgeCases` |
| 11 | строка НЦС `01-02-001-01` | `N = 56 820`, `M = 1 050` → `81 489 486 ₽` | `TestCostEdgeCases` |
| 12 | веса 60/10/30, все `applied` | `25 267 216 ₽`, `117 741 ₽/м²` | `TestSeedCombinedGolden` |
| 13 | 60/10, `cost` off | `23 848 316 ₽` | `TestCombinedWeightsVariants` |
| 14 | 60/40, `income` off | `26 815 668 ₽` | `TestCombinedWeightsVariants` |
| 15 | `Σw = 0` | итог `0` + `zero_weight_sum` | `TestCombinedWeightsVariants` |
| 16 | `subject_area_m2 = 0` | ошибка `must_be_positive` (расхождение с legacy, §11.1) | `TestLegacySubjectAreaFallbackNotReproduced` |
| 17 | ставка аналогов `1 198` подставлена вручную | `19 607 458 ₽` | `TestSeedIncomeWithAppliedRentRate` |
| 18 | регион `Иркутская область (1 зона)` | `Kper = 1.06`, стоимость пересчитана | `TestCostEdgeCases` |
| 19 | регион `Республика Адыгея` (таблица 3) | `Kreg = 0.99`, ключ — вторая колонка | `TestCostEdgeCases` |
| 20 | демо-значения seed | `23 200 000`/`28 578 000`/`23 840 000` не воспроизводятся; 60/10 → `23 848 316` (Δ 8 316) | `TestDemoSeedValuesAreNotReproducible` |
| 21 | произвольные веса (шаг 0,01 %) | `23 840 000` достижимо только при `8.32/29.02/62.66`, которых нет в seed | `TestDemoValueReachableOnlyWithNonSeedWeights` |

Проверяются также: детерминизм и независимость `input_hash` от порядка ключей
(`TestDeterminism`, `TestInputHashKeyOrderIndependent`), канонизация decimal
(`TestInputHashDecimalNormalisation`), неизменяемость спецификаций
(`TestCatalogChecksums`), структура шагов (`TestStepsInvariants`), загрузка и выбор строк
НЦС (`internal/ncs`), контракт OpenAPI (`contract_test.go`), API и идемпотентность
(`internal/api`), сообщения очереди и payload по схеме (`internal/worker`).

Команды:

```powershell
Set-ExecutionPolicy -Scope Process -ExecutionPolicy Bypass -Force
. .\scripts\dev\goenv.ps1
go build ./services/valuation/...
go test ./services/valuation/...
go vet ./services/valuation/...
```

Интеграционные тесты (реальный PostgreSQL, `tests/integration/valuation_*` и
`internal/store/pg_integration_test.go`) требуют `VALUATION_TEST_DB_URL` /
`VALUATION_TEST_MIGRATE_DB_URL` и запускаются с `-tags integration`. В среде, где
Docker недоступен, они **пропускаются** — фактический прогон против контейнеров не
выполнялся.

---

## 13. Ограничения и что требует решения эксперта

1. **Соответствие нормативам не проверено.** Формулы — только из существующего кода;
   статус каталога `requires_expert_review`.
2. **Источник `N` для затратного подхода**: seed `95 000` против таблицы `56 820` (§4.2).
3. **Единица веса строки** (`w`): доли (seed) или проценты (`AnalogsScreenV2.jsx:167`).
   Формула переносит обе, но контракт API не фиксирует одну; нормализация делает результат
   одинаковым.
4. **Диапазон `low/high`**: формулы нет, решение о методике диапазона не принято (§5).
5. **Модель поправок**: каноническая — `calculation_comparable_rows`
   (`adjTorg/adjLoc/adjRep/adjFlr`); вторая модель `analogsDetailed.adjRows` (витрина)
   в расчёт не переносится.
6. **Происхождение `23 840 000`** не установлено (§5.1); подгонки нет.
7. **Отчёт** имеет собственную реализацию формул (`ReportScreenV2.jsx:46-67`), паритет с
   ней не заявлен (§11.6).
8. **Затратный подход не учитывает износ и земельный участок** — в исходной формуле их нет.
9. **НЦС без интерполяции по мощности** — как в исходной системе.
