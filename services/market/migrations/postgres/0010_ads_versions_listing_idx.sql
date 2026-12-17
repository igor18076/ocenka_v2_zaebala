-- Индекс по ads_versions.listing_id для FK ads_versions_listing_id_fkey
-- (ON DELETE CASCADE) и выборок версий по объявлению.
-- Без него каскадное удаление/обновление listing_id сканирует всю таблицу
-- версий (на 6,5 млн строк удаление 2,9 тыс. осиротевших listings упиралось
-- в statement_timeout 6 мин).
CREATE INDEX IF NOT EXISTS ads_versions_listing_idx ON ads_versions (listing_id);
