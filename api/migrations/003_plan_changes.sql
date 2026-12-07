-- Changes to one meal of one day's plan, e.g. "no fish today: tofu at lunch".
-- Made by the Claude connector (api/mcp.go) or in the app ("Back to plan").
-- Kept apart from diet_days on purpose: the log of what was eaten and the plan
-- of what to eat each have their own last-write-wins row, so a plan change
-- made by Claude can never overwrite meals logged on a phone that was offline.
-- data: {"items": [...], "note": "...", "by": "claude"}; {} means "back to the plan".
CREATE TABLE plan_changes (
    day        date NOT NULL,
    meal       text NOT NULL CHECK (meal IN ('pre', 'bf', 'lunch', 'dinner', 'night')),
    data       jsonb NOT NULL CHECK (jsonb_typeof(data) = 'object'),
    updated_at timestamptz NOT NULL,
    rev        bigint NOT NULL DEFAULT nextval('diet_rev'),
    PRIMARY KEY (day, meal)
);
CREATE INDEX plan_changes_rev ON plan_changes (rev);
