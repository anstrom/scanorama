UPDATE scan_jobs SET stage_variant = 'ubiquiti.discovery'
WHERE smart_stage = 'device_identification' AND stage_variant = 'unifi_model';
