-- 0024: M10c-B10 pack units and density (TODO 21 follow-up). An item may have one pack ("bag" of 50 kg):
-- quantities may then be entered with the unit "pack" (= pack_qty in the item's unit). density (kg per litre)
-- lets a weight be entered for a volume item and the other way round (1 l of a 1.2 kg/l liquid = 1.2 kg).
-- No personal data.
ALTER TABLE items
  ADD COLUMN pack_name text NOT NULL DEFAULT '' CHECK (length(pack_name) <= 40),
  ADD COLUMN pack_qty  numeric CHECK (pack_qty > 0 AND pack_qty <= 1e9),
  ADD COLUMN density   numeric CHECK (density > 0 AND density <= 100);

-- "pack" as a unit code, so a move keeps what was typed (stock_moves.entered_unit references units). Inactive:
-- it is never listed or picked as a unit of its own; stock.Convert reads it as the item's own pack.
INSERT INTO units (code, kind, names, to_base, active) VALUES ('pack', 'count', '{"en": "pack", "hi": "पैक"}', 1, false)
ON CONFLICT (code) DO NOTHING;
