-- 0021 (M10c-B5, TODOs 21/25/26/27): stock, money and harvest backlog.
-- Stock: a transfer is two moves (out of one store, into another) sharing transfer_id, at the same FIFO cost;
-- entered_qty/entered_unit keep what the person typed when it was converted to the item's unit.
-- Harvest: a lot may be linked to a stock item (lots.item_id): recording it posts harvest_in, a sale posts
-- sale_out, a cancelled/returned sale and a spoiled lot post the matching move. Lots merge into a new lot
-- (lot_moves kind 'merge'). Sales get transport details, returns (credit lowers the total) and complaints.

ALTER TABLE stock_moves
  ADD COLUMN transfer_id  uuid,
  ADD COLUMN entered_qty  numeric,
  ADD COLUMN entered_unit text REFERENCES units(code);
CREATE INDEX stock_moves_transfer ON stock_moves(transfer_id) WHERE transfer_id IS NOT NULL;

-- Balance per item and store (NULL store = not kept in a named store).
CREATE VIEW item_store_stock AS
  SELECT item_id, org_id, store_id, sum(qty) AS balance
  FROM stock_moves GROUP BY item_id, org_id, store_id;

-- ---------------------------------------------------------------- harvest ↔ stock
ALTER TABLE lots ADD COLUMN item_id uuid REFERENCES items(id);
ALTER TABLE lots DROP CONSTRAINT lots_status_check;
ALTER TABLE lots ADD CONSTRAINT lots_status_check CHECK (status IN ('in_store','part_sold','sold','processed','wasted','split','merged'));
ALTER TABLE lot_moves DROP CONSTRAINT lot_moves_kind_check;
ALTER TABLE lot_moves ADD CONSTRAINT lot_moves_kind_check CHECK (kind IN ('split','store','process','spoil','sale','sale_return','merge'));

-- ---------------------------------------------------------------- sales: transport
ALTER TABLE sales
  ADD COLUMN transporter_id uuid REFERENCES parties(id),
  ADD COLUMN vehicle_no     text NOT NULL DEFAULT '' CHECK (length(vehicle_no) <= 20),
  ADD COLUMN freight        numeric CHECK (freight >= 0),
  ADD COLUMN freight_by     text CHECK (freight_by IN ('farm','buyer')),
  ADD COLUMN returned       numeric NOT NULL DEFAULT 0 CHECK (returned >= 0);
COMMENT ON COLUMN sales.vehicle_no IS 'pii=identifier(vehicle registration; may identify a sole-trader driver) basis=contract retention=org+grace';

-- ---------------------------------------------------------------- sales: returns
CREATE TABLE sale_returns (
  id           uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id       uuid NOT NULL REFERENCES orgs(id),
  sale_id      uuid NOT NULL REFERENCES sales(id),
  sale_line_id uuid NOT NULL REFERENCES sale_lines(id),
  date         date NOT NULL,
  qty          numeric NOT NULL CHECK (qty > 0),
  credit       numeric NOT NULL DEFAULT 0 CHECK (credit >= 0),
  restock      boolean NOT NULL DEFAULT true,          -- false = wasted (not back on the lot)
  reason       text NOT NULL DEFAULT '' CHECK (length(reason) <= 500),
  created_at   timestamptz NOT NULL DEFAULT now(),
  created_by   uuid
);
CREATE INDEX sale_returns_sale ON sale_returns(sale_id);
COMMENT ON COLUMN sale_returns.reason IS 'pii=free_text(may name a person; UI says not to) basis=contract retention=org+grace';

-- ---------------------------------------------------------------- sales: complaints
CREATE TABLE sale_complaints (
  id          uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id      uuid NOT NULL REFERENCES orgs(id),
  sale_id     uuid NOT NULL REFERENCES sales(id),
  lot_id      uuid REFERENCES lots(id),
  date        date NOT NULL,
  kind        text NOT NULL CHECK (kind IN ('quality','quantity','damage','residue','late','other')),
  details     text NOT NULL DEFAULT '' CHECK (length(details) <= 2000),
  status      text NOT NULL DEFAULT 'open' CHECK (status IN ('open','resolved')),
  resolution  text NOT NULL DEFAULT '' CHECK (length(resolution) <= 2000),
  version     int NOT NULL DEFAULT 1,
  created_at  timestamptz NOT NULL DEFAULT now(),
  created_by  uuid,
  updated_at  timestamptz NOT NULL DEFAULT now(),
  updated_by  uuid,
  deleted_at  timestamptz
);
CREATE TRIGGER sale_complaints_updated BEFORE UPDATE ON sale_complaints FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX sale_complaints_sale ON sale_complaints(sale_id) WHERE deleted_at IS NULL;
CREATE INDEX sale_complaints_open ON sale_complaints(org_id, status, date DESC) WHERE deleted_at IS NULL;
COMMENT ON COLUMN sale_complaints.details IS 'pii=free_text(may name a person; UI says not to) basis=contract retention=org+grace';
COMMENT ON COLUMN sale_complaints.resolution IS 'pii=free_text(may name a person; UI says not to) basis=contract retention=org+grace';

-- Payments may mix purchase and sale allocations (netting a party that is both supplier and buyer).
COMMENT ON COLUMN payments.allocations IS '[{"purchase_id"|"sale_id": uuid, "amount": n}]; out: purchases add, sales net off; in: the reverse';
