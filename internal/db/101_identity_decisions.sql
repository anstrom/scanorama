-- What operators decided about a host: its hardware, its pinned OS and its
-- software. Rows are only added. A merge moves them to the surviving host.
-- docs/PRODUCT_INVENTORY.md has the rules, internal/identity applies them.
-- identity_reviews stays for the claims it is about until #2166.
CREATE TABLE IF NOT EXISTS identity_decisions (
    id uuid PRIMARY KEY,
    host_id uuid NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
    action text NOT NULL CHECK (action IN ('select', 'reject', 'unknown', 'none', 'revoke')),
    kind text NOT NULL CHECK (kind IN ('', 'hardware', 'os', 'software')), -- '' for a revoke
    address inet,                                                          -- of software only
    transport text NOT NULL,
    port integer NOT NULL,
    virtual_host text NOT NULL,
    product_id text NOT NULL, -- '' if the target is a label or there is none
    label text NOT NULL,
    family text NOT NULL,     -- '' for a detail that the operator didn't state
    version text NOT NULL,
    edition text NOT NULL,
    build text NOT NULL,
    confirmed boolean NOT NULL, -- an OS pin that confirms the detected OS
    reason text NOT NULL,
    decided_at timestamptz NOT NULL,
    UNIQUE (host_id, id),
    CHECK ((action = 'revoke') = (kind = '')),
    CHECK (product_id = '' OR label = ''),
    CHECK (CASE WHEN kind = 'software'
        THEN address IS NOT NULL AND transport IN ('tcp', 'udp') AND port BETWEEN 1 AND 65535
        ELSE address IS NULL AND transport = '' AND port = 0 AND virtual_host = '' END)
);
CREATE INDEX IF NOT EXISTS identity_decisions_history ON identity_decisions(host_id, decided_at, id);

-- The decisions that nothing replaced or undid, so that a page of hosts can be
-- read without their history. They follow a decision that moves to another host.
CREATE TABLE IF NOT EXISTS identity_live_decisions (
    host_id uuid NOT NULL,
    decision_id uuid NOT NULL,
    PRIMARY KEY (host_id, decision_id),
    FOREIGN KEY (host_id, decision_id) REFERENCES identity_decisions(host_id, id)
        ON UPDATE CASCADE ON DELETE CASCADE
);

-- Which decisions a decision replaced or undid. Each one ends once.
CREATE TABLE IF NOT EXISTS identity_decision_supersedes (
    decision_id uuid NOT NULL REFERENCES identity_decisions(id) ON DELETE CASCADE,
    superseded_id uuid NOT NULL UNIQUE REFERENCES identity_decisions(id) ON DELETE CASCADE,
    PRIMARY KEY (decision_id, superseded_id)
);
