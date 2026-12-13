-- Where an environment's sessions may connect: 'open' (anywhere but the host,
-- the tailnet and other sandboxes) or 'allowlist' (only the hosts in
-- egress_allow, one per line, plus those the agents need).
ALTER TABLE environments ADD COLUMN egress_mode TEXT NOT NULL DEFAULT 'open' CHECK (egress_mode IN ('open', 'allowlist'));
ALTER TABLE environments ADD COLUMN egress_allow TEXT NOT NULL DEFAULT '';

-- The egress policy a sandbox last started with, as JSON ('' = open).
ALTER TABLE sandboxes ADD COLUMN egress TEXT NOT NULL DEFAULT '';
