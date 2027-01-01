-- Older certificates did not record these subject attributes.
ALTER TABLE certificates ADD COLUMN subject_organizations text[], ADD COLUMN subject_units text[];
