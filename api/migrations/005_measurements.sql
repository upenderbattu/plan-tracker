-- Body measurements per trainee (feature flag "measurements"). Only the
-- trainee and the coach can read them; never shown on the team list.
-- One entry per trainee per day; every field is optional, but not all empty.
CREATE TABLE measurements (
    trainee_id bigint NOT NULL REFERENCES trainees (id) ON DELETE CASCADE,
    day        date NOT NULL,
    weight_kg  numeric(4,1) CHECK (weight_kg BETWEEN 20 AND 400),
    chest_cm   numeric(4,1) CHECK (chest_cm BETWEEN 10 AND 300),
    waist_cm   numeric(4,1) CHECK (waist_cm BETWEEN 10 AND 300),
    hips_cm    numeric(4,1) CHECK (hips_cm BETWEEN 10 AND 300),
    arm_cm     numeric(4,1) CHECK (arm_cm BETWEEN 10 AND 300),
    thigh_cm   numeric(4,1) CHECK (thigh_cm BETWEEN 10 AND 300),
    entered_by text NOT NULL CHECK (entered_by IN ('trainee', 'coach')),
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (trainee_id, day),
    CHECK (num_nonnulls(weight_kg, chest_cm, waist_cm, hips_cm, arm_cm, thigh_cm) > 0)
);
