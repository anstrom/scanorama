-- Scores are resolved from the inventory snapshot, including after an upgrade.
ALTER TABLE hosts DROP COLUMN knowledge_score;
