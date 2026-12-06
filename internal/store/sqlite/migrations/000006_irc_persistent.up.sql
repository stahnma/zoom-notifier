-- Opt-in long-lived IRC connection per config. Default keeps the original
-- connect-per-message behavior.
ALTER TABLE irc_configs ADD COLUMN persistent BOOLEAN DEFAULT 0;
