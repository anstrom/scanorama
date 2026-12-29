ALTER TABLE certificates
    ADD COLUMN ip_sans inet[],
    ADD COLUMN authority_key_id text;
