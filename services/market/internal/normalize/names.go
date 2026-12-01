package normalize

import "strings"

// NameKey нормализует название территории для поиска в справочнике:
// нижний регистр, ё→е, без пунктуации и типовых сокращений («г.», «гор.»,
// «обл.»), без кавычек. Это ключ сопоставления, а не отображаемое имя.
func NameKey(s string) string {
	key := normalizeKey(s)
	for _, prefix := range []string{"г ", "гор ", "город ", "п ", "пос ", "поселок ", "с ", "село ",
		"рп ", "р п ", "обл ", "область ", "край ", "респ ", "республика ", "р н ", "район "} {
		key = strings.TrimPrefix(key, prefix)
	}
	return strings.TrimSpace(key)
}
