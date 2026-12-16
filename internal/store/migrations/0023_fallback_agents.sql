-- The agents that continue a user's session when its agent's plan limit runs
-- out, in order, as a JSON list. '' = wait for the limit to reset.
ALTER TABLE users ADD COLUMN fallback_agents TEXT NOT NULL DEFAULT '';
