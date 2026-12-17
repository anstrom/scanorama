-- Migration 048: normalize certificates.tls_version
--
-- The zgrab2 banner path stored the ServerHello legacy version ("TLSv1.2") for
-- every TLS 1.3 handshake, and its own spelling ("TLSv1.x") instead of the
-- "TLS 1.x" the stdlib path uses. Both paths now store the negotiated version
-- as "TLS 1.x".
--
-- 1. Rows that negotiated a cipher suite defined only for TLS 1.3 are TLS 1.3,
--    whatever version they were stored with: TLS 1.2 and earlier cannot use
--    those suites.
-- 2. The remaining zgrab2-style names are renamed to the common format.
--
-- key_type is not backfilled: it comes from the certificate, which is not
-- stored. It is filled in on the next banner grab of the port.

UPDATE certificates
SET tls_version = 'TLS 1.3'
WHERE cipher_suite IN (
        'TLS_AES_128_GCM_SHA256',
        'TLS_AES_256_GCM_SHA384',
        'TLS_CHACHA20_POLY1305_SHA256',
        'TLS_AES_128_CCM_SHA256',
        'TLS_AES_128_CCM_8_SHA256'
    )
  AND tls_version IS DISTINCT FROM 'TLS 1.3';

UPDATE certificates
SET tls_version = CASE tls_version
        WHEN 'SSLv3'   THEN 'SSL 3.0'
        WHEN 'TLSv1.0' THEN 'TLS 1.0'
        WHEN 'TLSv1.1' THEN 'TLS 1.1'
        WHEN 'TLSv1.2' THEN 'TLS 1.2'
        WHEN 'TLSv1.3' THEN 'TLS 1.3'
    END
WHERE tls_version IN ('SSLv3', 'TLSv1.0', 'TLSv1.1', 'TLSv1.2', 'TLSv1.3');
