-- Apply to an existing installation; all legacy accounts, keys and usage remain intact.
BEGIN;
CREATE TABLE IF NOT EXISTS platform_identities (
 installation_id varchar(128) NOT NULL,
 external_id varchar(255) NOT NULL,
 issuer text NOT NULL,
 subject varchar(255) NOT NULL,
 user_id bigint NOT NULL REFERENCES users(id),
 suspended_key_id bigint REFERENCES api_keys(id),
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (installation_id, external_id),
 UNIQUE (issuer, subject),
 UNIQUE (user_id)
);
CREATE TABLE IF NOT EXISTS integration_projects (
 installation_id varchar(128) PRIMARY KEY,
 project_id bigint NOT NULL UNIQUE REFERENCES projects(id),
 created_at timestamptz NOT NULL DEFAULT now()
);
-- Only authenticated integration transactions can synchronize the managed creator's role/access.
CREATE OR REPLACE FUNCTION protect_platform_creator() RETURNS trigger AS $$
DECLARE creator_id bigint;
BEGIN
  SELECT creator_user_id INTO creator_id FROM platform_settings WHERE id = 1;
  IF OLD.id = creator_id THEN
    IF TG_OP = 'DELETE' THEN
      RAISE EXCEPTION 'platform creator cannot be deleted';
    END IF;
    IF NEW.id IS DISTINCT FROM OLD.id OR NEW.status <> 'active' OR NEW.removed_at IS NOT NULL THEN
      RAISE EXCEPTION 'platform creator cannot be removed';
    END IF;
    IF (NEW.role <> 'admin' OR NEW.access_status <> 'active') AND NOT (
      COALESCE(current_setting('app.managed_identity_sync', true), '') = OLD.id::text AND
      EXISTS (SELECT 1 FROM platform_identities WHERE user_id = OLD.id)
    ) THEN
      RAISE EXCEPTION 'platform creator must remain active admin';
    END IF;
  END IF;
  IF TG_OP = 'DELETE' THEN RETURN OLD; ELSE RETURN NEW; END IF;
END;
$$ LANGUAGE plpgsql;
COMMIT;
