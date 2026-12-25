-- +goose Up
-- Adaptive bitrate: videos are offered as multi-bitrate m3u8 playlists,
-- transcoded while playing; the whole endpoint is read-only while it is on.
ALTER TABLE easycloud_dav_configs ADD COLUMN adaptive TINYINT(1) NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE easycloud_dav_configs DROP COLUMN adaptive;
