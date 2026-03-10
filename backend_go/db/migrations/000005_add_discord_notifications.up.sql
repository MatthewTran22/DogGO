ALTER TABLE monitors ADD COLUMN notify_discord BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE monitors ADD COLUMN discord_channel_id TEXT
  CONSTRAINT discord_channel_id_snowflake CHECK (discord_channel_id ~ '^\d{17,21}$');
