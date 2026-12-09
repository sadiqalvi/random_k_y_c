-- Singleton control and rolling reservations: row lock coordinates worker replicas.
CREATE TABLE IF NOT EXISTS kyc_agent_schedule (
 id integer PRIMARY KEY CHECK (id=1),
 state jsonb NOT NULL
);
