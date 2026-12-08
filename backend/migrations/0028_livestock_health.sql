-- M12-B2: livestock health & breeding (DATA_MODEL "Livestock", RULES §16).
-- Drug labels carry milk/meat withdrawal days (like PHI on sprays); treatments set withdrawal dates on the event and
-- the animal/group keeps the latest "withheld until"; vaccination/deworming repeat as "next due"; breeding chain
-- service → pregnancy check → expected birth → birth (offspring created with dam/sire).

-- ---------------------------------------------------------------- item categories for livestock
INSERT INTO lookup_values(list_key, code, labels, sort) VALUES
 ('item_category','vet_medicine','{"en":"Animal medicine","hi":"पशु दवा"}',10),
 ('item_category','vaccine','{"en":"Animal vaccine","hi":"पशु टीका"}',11),
 ('item_category','semen','{"en":"Semen straw","hi":"वीर्य स्ट्रॉ"}',12),
 ('item_category','feed','{"en":"Animal feed","hi":"पशु आहार"}',13),
 ('item_category','fodder','{"en":"Fodder","hi":"चारा"}',14),
 ('item_category','mineral','{"en":"Mineral mixture","hi":"खनिज मिश्रण"}',15)
ON CONFLICT DO NOTHING;

-- ---------------------------------------------------------------- drug label on the farm's item
ALTER TABLE items
  ADD COLUMN milk_withdrawal_days int CHECK (milk_withdrawal_days BETWEEN 0 AND 365),  -- milk and eggs
  ADD COLUMN meat_withdrawal_days int CHECK (meat_withdrawal_days BETWEEN 0 AND 365),
  ADD COLUMN repeat_days int CHECK (repeat_days BETWEEN 1 AND 3650);                    -- vaccine/dewormer: next dose after

-- ---------------------------------------------------------------- events
ALTER TABLE animal_events
  ADD CONSTRAINT animal_events_item_fk FOREIGN KEY (item_id) REFERENCES items(id),
  ADD COLUMN expected_on date,   -- service / pregnancy check: expected birth
  ADD COLUMN next_due_on date;   -- vaccination / deworming / treatment: next dose
CREATE INDEX animal_events_due ON animal_events(org_id, next_due_on) WHERE deleted_at IS NULL AND next_due_on IS NOT NULL;
CREATE INDEX animal_events_item ON animal_events(item_id) WHERE item_id IS NOT NULL;

-- ---------------------------------------------------------------- what the events decide
ALTER TABLE animals
  ADD COLUMN milk_withheld_until date,    -- latest withdrawal of the animal's own treatments (milk and eggs)
  ADD COLUMN meat_withheld_until date,
  ADD COLUMN expected_birth_on date,      -- set while pregnant
  ADD COLUMN withdrawal_override text NOT NULL DEFAULT '' CHECK (length(withdrawal_override) <= 300);
ALTER TABLE animal_groups
  ADD COLUMN milk_withheld_until date,    -- treatments recorded on the whole group
  ADD COLUMN meat_withheld_until date;
CREATE INDEX animals_expected_birth ON animals(org_id, expected_birth_on) WHERE deleted_at IS NULL AND expected_birth_on IS NOT NULL;
COMMENT ON COLUMN animals.withdrawal_override IS 'pii=free_text(reason an animal left during meat withdrawal; may name a person) basis=legal_obligation retention=org+grace';
