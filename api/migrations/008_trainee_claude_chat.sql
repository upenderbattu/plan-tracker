-- A trainee's own Claude chat, opened from their page to log food. Only the
-- address is stored; it opens for nobody but the owner of that Claude account.
ALTER TABLE trainees ADD COLUMN claude_chat text NOT NULL DEFAULT ''
    CHECK (claude_chat = '' OR claude_chat ~ '^https://claude\.ai/chat/[0-9a-f-]{36}$');
