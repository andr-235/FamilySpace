-- +goose Up
-- Монотонный счётчик подписи участника на пространство.
--
-- author_alias исторически строится из номера членства, но сама строка
-- членства может быть удалена при очистке аккаунта. Счётчик хранится в
-- spaces и переживает удаление членств, поэтому номер подписи не повторяется
-- и не смешивает авторство разных людей в общей истории.

ALTER TABLE spaces
    ADD COLUMN author_alias_seq integer NOT NULL DEFAULT 1,
    ADD CONSTRAINT spaces_author_alias_seq_check CHECK (author_alias_seq >= 1);

-- Существующие пространства продолжают нумерацию с максимальной уже выданной
-- подписи, а не с количества оставшихся членств. Для пустой базы или
-- пространства без подписей остаётся значение 1 (владелец).
UPDATE spaces s
SET author_alias_seq = greatest(
    coalesce(
        (
            SELECT max((regexp_match(m.author_alias, '([0-9]+)$'))[1]::integer)
            FROM memberships m
            WHERE m.space_id = s.id
        ),
        1
    ),
    1
);

-- +goose Down
-- Откат не предусмотрен: миграции только вперёд.
SELECT 1;
