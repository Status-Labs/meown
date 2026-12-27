# File storage

Attachments, previews and avatars are files, in an S3-compatible bucket (such as Tigris) or under
`MEOWN_DATA_DIR/files`. Everything about them (name, type, uploader, message) is in Postgres.

## Layout
```
attachments/date=2026-12-24/conversation_id=7/<random>.png   uploads, as sent
thumbnails/date=2026-12-24/conversation_id=7/<random>.jpg    previews of large images
previews/date=2026-12-24/conversation_id=7/<random>          images of link previews
avatars/<random>.jpg                                         profile pictures
```
- `date` is the upload day in UTC. `conversation_id` matches `conversations.id`.
- Paths hold only what never changes, so files never need to move. They leave out file names and
  user names, which are private and can change.
- `files.blob_key` and `files.thumb_key` in Postgres hold the full path. `users.avatar` holds only
  the random part.
- Files stored before this layout are at the top level and keep working.

## Querying with DuckDB
The bucket says what is stored; Postgres says what it is. DuckDB can read both. Use a read-only
bucket key and a read-only database login: these queries can see private messages and files.
```sql
INSTALL httpfs; LOAD httpfs;
CREATE SECRET tigris (TYPE s3, KEY_ID '…', SECRET '…', ENDPOINT 't3.storage.dev', REGION 'auto');

CREATE VIEW stored AS
SELECT split_part(key, '/', 1) AS kind,
       try_cast(regexp_extract(key, 'date=([0-9-]+)', 1) AS DATE) AS date,
       try_cast(regexp_extract(key, 'conversation_id=(\d+)', 1) AS BIGINT) AS conversation_id,
       key, size
FROM (SELECT replace(filename, 's3://meown/', '') AS key, size FROM read_blob('s3://meown/**'));

-- Storage per day and conversation
SELECT date, conversation_id, count(*) AS files, sum(size) AS bytes
FROM stored WHERE kind = 'attachments' GROUP BY ALL ORDER BY date;

INSTALL postgres; LOAD postgres;
ATTACH 'postgres://…' AS meown (TYPE postgres, READ_ONLY);

-- Largest files, with their names and who sent them
SELECT f.name, f.content_type, u.username, s.date, s.size
FROM stored s JOIN meown.files f ON f.blob_key = s.key JOIN meown.users u ON u.id = f.uploader_id
ORDER BY s.size DESC;
```
`filename` and `size` come from the bucket's file list, so these don't download the files.

## Analytics later (DuckLake)
Put tables for analytics (Parquet, or a DuckLake) in **their own bucket**, not this one. Then
analytics tools never need a key that can open people's files, and the Meown server can't touch the
tables. Use the same `date=…` folders: for Parquet, CSV and JSON, DuckDB turns them into columns.
