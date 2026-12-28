-- When the port was last found open in the period, as closed_at is for closed. A
-- later filtered state replaces neither, so a decision about software on the port
-- can tell whether it opened again after it was closed.
ALTER TABLE address_ports ADD COLUMN IF NOT EXISTS opened_at timestamptz;

-- Migration 102's function, which also keeps opened_at.
CREATE OR REPLACE FUNCTION record_port_state(
    origin evidence_origin, port integer, transport text, state text, service text, report_id uuid
) RETURNS void LANGUAGE sql AS $$
    INSERT INTO address_ports AS a (ip_address, port, transport, period, state, service, observed_at, report_id,
        closed_at, mac, opened_at)
    SELECT origin.address, port, transport, origin.period, state, service, origin.observed_at, report_id,
        CASE WHEN state = 'closed' THEN origin.observed_at END, origin.mac,
        CASE WHEN state = 'open' THEN origin.observed_at END
    WHERE origin.observed_at IS NOT NULL
    ON CONFLICT (ip_address, port, transport) DO UPDATE SET
        (period, state, service, observed_at, report_id, mac) = (
            SELECT w.period, w.state, w.service, w.observed_at, w.report_id, w.mac
            FROM (VALUES
                (a.period, a.state, a.service, a.observed_at, a.report_id, a.mac),
                (EXCLUDED.period, EXCLUDED.state, EXCLUDED.service, EXCLUDED.observed_at, EXCLUDED.report_id,
                 EXCLUDED.mac)
            ) w(period, state, service, observed_at, report_id, mac)
            ORDER BY w.period DESC, w.observed_at DESC, port_state_rank(w.state) DESC, w.report_id DESC
            LIMIT 1),
        closed_at = CASE WHEN a.period = EXCLUDED.period
            THEN GREATEST(a.closed_at, EXCLUDED.closed_at) ELSE EXCLUDED.closed_at END,
        opened_at = CASE WHEN a.period = EXCLUDED.period
            THEN GREATEST(a.opened_at, EXCLUDED.opened_at) ELSE EXCLUDED.opened_at END
    WHERE a.period <= EXCLUDED.period
$$;
