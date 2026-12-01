package methodology

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

// CanonicalJSON — каноническая сериализация для хеширования: struct-поля в
// порядке объявления, ключи map сортируются encoding/json, decimal — строкой.
// Одинаковые значения → одинаковые байты.
func CanonicalJSON(v any) ([]byte, error) {
	return json.Marshal(v)
}

// InputHash = sha256(канонический JSON снимка входа).
//
// Хеш не зависит от порядка ключей в исходном JSON-запросе (вход разбирается в
// типизированную структуру и сериализуется заново), но зависит от порядка
// элементов массивов и от нормализованной записи decimal. Методика и её версия
// в хеш НЕ входят: один и тот же снимок можно пересчитать другой методикой,
// поэтому уникальность расчёта — (tenant, method_code, method_version, input_hash).
func InputHash(in Input) (string, error) {
	raw, err := CanonicalJSON(in)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// HashBytes возвращает sha256-хеш байтов в hex.
func HashBytes(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
