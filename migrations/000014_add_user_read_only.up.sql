-- A read-only account can sign in and look around but not change anything:
-- the public demo account. Set it with SQL or the simulator's -demo-read-only.
ALTER TABLE users ADD COLUMN IF NOT EXISTS read_only boolean NOT NULL DEFAULT false;
