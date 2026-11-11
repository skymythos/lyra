-- Legacy reservations retain NULL because their full entry protocol is unknown.
ALTER TABLE supply_reservations ADD COLUMN IF NOT EXISTS entry_protocol varchar(64);
