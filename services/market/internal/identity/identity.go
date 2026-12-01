// Package identity вычисляет стабильные идентификаторы рынка.
//
// Правило ТЗ (§4.3.2): идентификатор наблюдения не должен быть случайным UUID —
// он детерминированно выводится из канонической идентичности источника и версии
// наблюдения. Здесь это sha256-хеш от кортежа:
//
//	observation_id = sha256( scope_key | source_code | external_id |
//	                         observed_at (UTC, мс) | schema_version |
//	                         normalization_version )
//	listing_id     = sha256( scope_key | source_code | external_id )
//	payload_sha256 = sha256( отсортированные пары нормализованных полей )
//
// # Почему observed_at входит в observation_id
//
// Одно объявление даёт много наблюдений (снимков) во времени: изменение цены или
// характеристик — это новое наблюдение, а не перезапись прежнего. observed_at —
// дата наблюдения из источника, приведённая к UTC с точностью до миллисекунды.
//
// # Коллизии и их обработка
//
//  1. Практическая коллизия sha256 (2^-128) не рассматривается как риск; при
//     обнаружении двух разных payload с одинаковым observation_id импорт
//     фиксирует конфликт (`observation_identity_conflict`) и отправляет строку в
//     quarantine, а не перезаписывает опубликованное наблюдение.
//  2. Настоящий риск — семантический: источник отдаёт только дату без времени,
//     либо два разных снимка одного объявления за один день. Тогда
//     observation_id совпадает при разном payload. Такие строки не «сливаются»
//     молча: при совпадении payload они дедуплицируются (duplicate), при
//     различии — отклоняются как конфликт идентичности. Изменение источника
//     (переиспользование external_id) лечится повышением normalization_version
//     или schema_version — это новая версия наблюдений, а не перезапись.
//  3. Коллизия listing_id означает, что два разных объекта в одном источнике
//     имеют одинаковый external_id; это ошибка источника. Импорт считает такие
//     строки валидными, но quality-флаг `listing_id_reused` фиксирует риск.
//
// Версии схемы и нормализации входят в хеш намеренно: изменение нормализации
// создаёт новые наблюдения при явном replay, а не меняет старые.
package identity

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Version — версия алгоритма идентичности (не путать с normalization_version
// данных). Меняется только при изменении формата канонической строки.
const Version = "id-v1"

// sep — разделитель полей канонической строки. Управляющий символ 0x1f
// выбран потому, что не встречается в нормализованных значениях.
const sep = "\x1f"

// ListingID вычисляет стабильный идентификатор объявления.
func ListingID(scopeKey, sourceCode, externalID string) string {
	return hash(Version + sep + scopeKey + sep + sourceCode + sep + externalID)
}

// ObservedAtKey приводит время наблюдения к канонической форме: UTC,
// миллисекундная точность. Более точные значения источника осознанно теряются —
// иначе перезагрузка файла с иной точностью создавала бы новые наблюдения.
func ObservedAtKey(t time.Time) string {
	return t.UTC().Truncate(time.Millisecond).Format("2006-01-02T15:04:05.000Z")
}

// ObservationID вычисляет стабильный идентификатор наблюдения.
func ObservationID(scopeKey, sourceCode, externalID string, observedAt time.Time, schemaVersion, normalizationVersion int) string {
	return hash(strings.Join([]string{
		Version,
		scopeKey,
		sourceCode,
		externalID,
		ObservedAtKey(observedAt),
		strconv.Itoa(schemaVersion),
		strconv.Itoa(normalizationVersion),
	}, sep))
}

// PayloadHash считает sha256 по отсортированным парам «поле=значение».
// Используется для дедупликации и для обнаружения конфликтов идентичности.
func PayloadHash(fields map[string]string) string {
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(fields[k])
		b.WriteByte(0x1e)
	}
	return hash(b.String())
}

// HashBytes возвращает sha256 hex произвольных данных (для checksum файлов).
func HashBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// ValidateSHA256Hex проверяет формат hex-дайджеста.
func ValidateSHA256Hex(s string) error {
	if len(s) != 64 {
		return fmt.Errorf("sha256 must be 64 hex chars, got %d", len(s))
	}
	if _, err := hex.DecodeString(s); err != nil {
		return fmt.Errorf("sha256 is not hex: %w", err)
	}
	return nil
}

func hash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}
