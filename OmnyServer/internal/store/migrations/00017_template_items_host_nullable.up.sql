-- Template items: разрешаем items без хоста (hostid = NULL) для шаблонных элементов.
ALTER TABLE items ALTER COLUMN hostid DROP NOT NULL;
