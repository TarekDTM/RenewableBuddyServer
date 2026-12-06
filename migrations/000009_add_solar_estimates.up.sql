-- Size of the solar system already installed on the site, if any; used to
-- compare actual output with the expected output for the location.
ALTER TABLE projects
    ADD COLUMN system_kwp NUMERIC(8, 3),
    ADD CONSTRAINT projects_system_kwp_check CHECK (system_kwp > 0);

-- Expected solar output per location from PVGIS, cached because it only
-- depends on the place (rounded to 0.01 degrees, about 1 km) and the data
-- changes only when PVGIS publishes a new dataset.
CREATE TABLE solar_estimates (
    latitude   NUMERIC(5, 2)  NOT NULL CHECK (latitude BETWEEN -90 AND 90),
    longitude  NUMERIC(6, 2)  NOT NULL CHECK (longitude BETWEEN -180 AND 180),
    estimate   JSONB          NOT NULL,
    fetched_at TIMESTAMPTZ    NOT NULL DEFAULT now(),
    PRIMARY KEY (latitude, longitude)
);
