-- M13-B3: procurement (DATA_MODEL "M13", RULES §17 Procurement).
-- purchase request → RFQ to several suppliers → quotes → comparison (landed cost per unit) → award → purchase
-- order (an existing purchase with po_no, status ordered) → partial goods receipts (GRN: received / rejected)
-- → invoice → payment. Each receipt posts its accepted goods to stock and to the ledger (event grn:<receipt id>
-- on the purchase) and writes an automatic vendor review (on time, quality, price) the user can correct.

-- ---------------------------------------------------------------- document numbers (PR/RFQ/PO/GRN<yy>-NNNN)
CREATE TABLE doc_counters (
  org_id uuid NOT NULL REFERENCES orgs(id),
  kind   text NOT NULL,
  yy     int NOT NULL,
  n      int NOT NULL DEFAULT 0,
  PRIMARY KEY (org_id, kind, yy)
);

CREATE FUNCTION doc_next_no(p_org uuid, p_kind text, p_date date) RETURNS text LANGUAGE plpgsql AS $$
DECLARE v_yy int := extract(year FROM p_date)::int % 100; v_n int;
BEGIN
  INSERT INTO doc_counters(org_id, kind, yy, n) VALUES (p_org, p_kind, v_yy, 1)
    ON CONFLICT (org_id, kind, yy) DO UPDATE SET n = doc_counters.n + 1 RETURNING n INTO v_n;
  RETURN p_kind || lpad(v_yy::text, 2, '0') || '-' || lpad(v_n::text, 4, '0');
END $$;

-- ---------------------------------------------------------------- purchase requests
CREATE TABLE purchase_requests (
  id           uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id       uuid NOT NULL REFERENCES orgs(id),
  no           text NOT NULL,
  need_by      date,
  target_type  text CHECK (target_type IN ('farm','field','crop_batch')),
  target_id    uuid,
  status       text NOT NULL DEFAULT 'open' CHECK (status IN ('open','rfq','ordered','cancelled')),
  notes        text NOT NULL DEFAULT '' CHECK (length(notes) <= 2000),
  requested_by uuid REFERENCES users(id),
  version      int NOT NULL DEFAULT 1,
  created_at   timestamptz NOT NULL DEFAULT now(),
  created_by   uuid,
  updated_at   timestamptz NOT NULL DEFAULT now(),
  updated_by   uuid,
  deleted_at   timestamptz,
  UNIQUE (org_id, no),
  CHECK ((target_type IS NULL) = (target_id IS NULL))
);
CREATE TRIGGER purchase_requests_updated BEFORE UPDATE ON purchase_requests FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX purchase_requests_list ON purchase_requests(org_id, created_at DESC, id DESC) WHERE deleted_at IS NULL;
COMMENT ON COLUMN purchase_requests.notes IS 'pii=free text basis=contract retention=org lifetime + grace';
COMMENT ON COLUMN purchase_requests.requested_by IS 'pii=identity (link to the requesting user) basis=contract retention=org lifetime + grace';

CREATE TABLE purchase_request_lines (
  id         uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id     uuid NOT NULL REFERENCES orgs(id),
  request_id uuid NOT NULL REFERENCES purchase_requests(id) ON DELETE CASCADE,
  item_id    uuid NOT NULL REFERENCES items(id),
  qty        numeric NOT NULL CHECK (qty > 0),
  note       text NOT NULL DEFAULT '' CHECK (length(note) <= 200),
  sort       int NOT NULL DEFAULT 0
);
CREATE INDEX purchase_request_lines_req ON purchase_request_lines(request_id, sort);

-- ---------------------------------------------------------------- RFQs and quotes
CREATE TABLE rfqs (
  id         uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id     uuid NOT NULL REFERENCES orgs(id),
  no         text NOT NULL,
  request_id uuid REFERENCES purchase_requests(id),
  title      text NOT NULL DEFAULT '' CHECK (length(title) <= 120),
  due_on     date,
  status     text NOT NULL DEFAULT 'open' CHECK (status IN ('open','awarded','cancelled')),
  notes      text NOT NULL DEFAULT '' CHECK (length(notes) <= 2000),
  version    int NOT NULL DEFAULT 1,
  created_at timestamptz NOT NULL DEFAULT now(),
  created_by uuid,
  updated_at timestamptz NOT NULL DEFAULT now(),
  updated_by uuid,
  deleted_at timestamptz,
  UNIQUE (org_id, no)
);
CREATE TRIGGER rfqs_updated BEFORE UPDATE ON rfqs FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX rfqs_list ON rfqs(org_id, created_at DESC, id DESC) WHERE deleted_at IS NULL;
COMMENT ON COLUMN rfqs.notes IS 'pii=free text basis=contract retention=org lifetime + grace';

CREATE TABLE rfq_lines (
  id      uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id  uuid NOT NULL REFERENCES orgs(id),
  rfq_id  uuid NOT NULL REFERENCES rfqs(id) ON DELETE CASCADE,
  item_id uuid NOT NULL REFERENCES items(id),
  qty     numeric NOT NULL CHECK (qty > 0),
  need_by date,
  sort    int NOT NULL DEFAULT 0
);
CREATE INDEX rfq_lines_rfq ON rfq_lines(rfq_id, sort);

CREATE TABLE rfq_parties (
  org_id   uuid NOT NULL REFERENCES orgs(id),
  rfq_id   uuid NOT NULL REFERENCES rfqs(id) ON DELETE CASCADE,
  party_id uuid NOT NULL REFERENCES parties(id),
  PRIMARY KEY (rfq_id, party_id)
);

CREATE TABLE quotes (
  id            uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id        uuid NOT NULL REFERENCES orgs(id),
  rfq_id        uuid NOT NULL REFERENCES rfqs(id),
  party_id      uuid NOT NULL REFERENCES parties(id),
  quoted_on     date NOT NULL,
  valid_until   date,
  delivery_days int NOT NULL DEFAULT 0 CHECK (delivery_days BETWEEN 0 AND 365),
  terms         text NOT NULL DEFAULT '' CHECK (length(terms) <= 500),
  freight       numeric NOT NULL DEFAULT 0 CHECK (freight >= 0 AND freight <= 1e12),   -- whole quote; shared by line value
  landed_total  numeric NOT NULL DEFAULT 0,                                           -- cache: lines incl. tax + freight
  status        text NOT NULL DEFAULT 'received' CHECK (status IN ('received','awarded','lost')),
  version       int NOT NULL DEFAULT 1,
  created_at    timestamptz NOT NULL DEFAULT now(),
  created_by    uuid,
  updated_at    timestamptz NOT NULL DEFAULT now(),
  updated_by    uuid,
  deleted_at    timestamptz
);
CREATE TRIGGER quotes_updated BEFORE UPDATE ON quotes FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE UNIQUE INDEX quotes_one_per_party ON quotes(rfq_id, party_id) WHERE deleted_at IS NULL;

CREATE TABLE quote_lines (
  id          uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id      uuid NOT NULL REFERENCES orgs(id),
  quote_id    uuid NOT NULL REFERENCES quotes(id) ON DELETE CASCADE,
  rfq_line_id uuid NOT NULL REFERENCES rfq_lines(id) ON DELETE CASCADE,
  price       numeric NOT NULL CHECK (price >= 0 AND price <= 1e12),    -- per item unit, before tax
  tax_pct     numeric NOT NULL DEFAULT 0 CHECK (tax_pct BETWEEN 0 AND 100),
  awarded     boolean NOT NULL DEFAULT false,
  UNIQUE (quote_id, rfq_line_id)
);
CREATE UNIQUE INDEX quote_lines_one_award ON quote_lines(rfq_line_id) WHERE awarded;

-- ---------------------------------------------------------------- purchase orders
ALTER TABLE purchases
  ADD COLUMN po_no       text,
  ADD COLUMN quote_id    uuid REFERENCES quotes(id),
  ADD COLUMN ordered_on  date,
  ADD COLUMN expected_on date;
CREATE UNIQUE INDEX purchases_po_no ON purchases(org_id, po_no) WHERE po_no IS NOT NULL;
-- a quote's freight share, carried into the line total and the stock cost
ALTER TABLE purchase_lines ADD COLUMN freight numeric NOT NULL DEFAULT 0 CHECK (freight >= 0);

-- ---------------------------------------------------------------- goods receipts
CREATE TABLE purchase_receipts (
  id          uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id      uuid NOT NULL REFERENCES orgs(id),
  purchase_id uuid NOT NULL REFERENCES purchases(id),
  no          text NOT NULL,
  date        date NOT NULL,
  received_by uuid REFERENCES users(id),
  document_id uuid REFERENCES documents(id),
  notes       text NOT NULL DEFAULT '' CHECK (length(notes) <= 2000),
  created_at  timestamptz NOT NULL DEFAULT now(),
  created_by  uuid,
  UNIQUE (org_id, no)
);
CREATE INDEX purchase_receipts_purchase ON purchase_receipts(purchase_id, date, id);
COMMENT ON COLUMN purchase_receipts.notes IS 'pii=free text basis=contract retention=org lifetime + grace';
COMMENT ON COLUMN purchase_receipts.received_by IS 'pii=identity (link to the receiving user) basis=contract retention=org lifetime + grace';

CREATE TABLE purchase_receipt_lines (
  id               uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id           uuid NOT NULL REFERENCES orgs(id),
  receipt_id       uuid NOT NULL REFERENCES purchase_receipts(id) ON DELETE CASCADE,
  purchase_line_id uuid NOT NULL REFERENCES purchase_lines(id),
  qty_received     numeric NOT NULL CHECK (qty_received > 0),
  qty_rejected     numeric NOT NULL DEFAULT 0 CHECK (qty_rejected >= 0),
  reason           text NOT NULL DEFAULT '' CHECK (length(reason) <= 200),
  CHECK (qty_rejected <= qty_received)
);
CREATE INDEX purchase_receipt_lines_receipt ON purchase_receipt_lines(receipt_id);
CREATE INDEX purchase_receipt_lines_line ON purchase_receipt_lines(purchase_line_id);

-- purchase_lines are rewritten (DELETE + INSERT) while a purchase is a draft; once received against they stay.

-- ---------------------------------------------------------------- vendor reviews
CREATE TABLE vendor_reviews (
  id          uuid PRIMARY KEY DEFAULT uuidv7(),
  org_id      uuid NOT NULL REFERENCES orgs(id),
  party_id    uuid NOT NULL REFERENCES parties(id),
  purchase_id uuid REFERENCES purchases(id),
  receipt_id  uuid UNIQUE REFERENCES purchase_receipts(id),
  date        date NOT NULL,
  on_time     smallint CHECK (on_time BETWEEN 1 AND 5),
  quality     smallint CHECK (quality BETWEEN 1 AND 5),
  price       smallint CHECK (price BETWEEN 1 AND 5),
  days_late   int,
  reject_pct  numeric,
  edited      boolean NOT NULL DEFAULT false,                  -- false = scores as filled automatically
  note        text NOT NULL DEFAULT '' CHECK (length(note) <= 500),
  version     int NOT NULL DEFAULT 1,
  created_at  timestamptz NOT NULL DEFAULT now(),
  created_by  uuid,
  updated_at  timestamptz NOT NULL DEFAULT now(),
  updated_by  uuid,
  deleted_at  timestamptz
);
CREATE TRIGGER vendor_reviews_updated BEFORE UPDATE ON vendor_reviews FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX vendor_reviews_party ON vendor_reviews(org_id, party_id, date DESC) WHERE deleted_at IS NULL;
COMMENT ON COLUMN vendor_reviews.note IS 'pii=free text (may describe a sole trader) basis=contract retention=org lifetime + grace';

-- vendor score (RULES §17): 0.4 on time + 0.4 quality + 0.2 price over the last 12 months' reviews; a part with no
-- scores drops out and the weights are re-normalised; needs >= 2 reviews, else null.
CREATE FUNCTION vendor_score(p_party uuid) RETURNS jsonb LANGUAGE sql STABLE AS $$
  WITH r AS (
    SELECT avg(on_time) ot, avg(quality) q, avg(price) pr, count(*) n FROM vendor_reviews
    WHERE party_id = p_party AND deleted_at IS NULL AND date > (org_today(org_id) - interval '12 months')::date
  )
  SELECT jsonb_build_object('reviews', n, 'on_time', round(ot, 2), 'quality', round(q, 2), 'price', round(pr, 2),
    'score', CASE WHEN n < 2 OR (ot IS NULL AND q IS NULL AND pr IS NULL) THEN NULL ELSE round(
      (coalesce(0.4 * ot, 0) + coalesce(0.4 * q, 0) + coalesce(0.2 * pr, 0))
      / ((CASE WHEN ot IS NULL THEN 0 ELSE 0.4 END) + (CASE WHEN q IS NULL THEN 0 ELSE 0.4 END) + (CASE WHEN pr IS NULL THEN 0 ELSE 0.2 END)), 2) END)
  FROM r
$$;

-- ---------------------------------------------------------------- ledger: a purchase received through goods receipts
-- posts one entry per receipt (event grn:<receipt id>) at the accepted quantity × unit cost (price incl. tax +
-- freight share per unit), instead of the single 'received' entry.
CREATE OR REPLACE FUNCTION ledger_sync_purchases(p_id uuid) RETURNS int LANGUAGE plpgsql AS $$
DECLARE p purchases; v_lines jsonb := '[]'; v_pay jsonb := '[]'; n int := 0; v_grn boolean; r record; v_amt numeric;
BEGIN
  SELECT * INTO p FROM purchases WHERE id = p_id;
  IF p.id IS NULL THEN RETURN 0; END IF;
  v_grn := EXISTS (SELECT 1 FROM purchase_receipts WHERE purchase_id = p.id);
  IF NOT v_grn AND p.deleted_at IS NULL AND p.status IN ('received','paid') AND p.total > 0 THEN
    v_lines := jsonb_build_array(
      ledger_line(CASE WHEN p.is_asset THEN 'fixed_assets' ELSE 'stock' END, p.total, 0),
      ledger_line('ap', 0, p.total, p.party_id));
  END IF;
  n := n + ledger_post(p.org_id, 'purchases', p.id, 'received', coalesce(p.received_on, p.date),
    'Purchase received' || CASE WHEN p.invoice_no <> '' THEN ' ' || p.invoice_no ELSE '' END, v_lines);
  FOR r IN SELECT g.id, g.no, g.date FROM purchase_receipts g WHERE g.purchase_id = p.id ORDER BY g.date, g.id LOOP
    SELECT coalesce(round(sum((rl.qty_received - rl.qty_rejected)
             * (coalesce(pl.price, 0) * (1 + pl.tax_pct / 100) + pl.freight / pl.qty)), 2), 0)
      INTO v_amt FROM purchase_receipt_lines rl JOIN purchase_lines pl ON pl.id = rl.purchase_line_id WHERE rl.receipt_id = r.id;
    v_lines := '[]';
    IF p.deleted_at IS NULL AND p.status NOT IN ('cancelled','rejected') AND v_amt > 0 THEN
      v_lines := jsonb_build_array(ledger_line('stock', v_amt, 0), ledger_line('ap', 0, v_amt, p.party_id));
    END IF;
    n := n + ledger_post(p.org_id, 'purchases', p.id, 'grn:' || r.id, r.date,
      'Goods received ' || r.no || coalesce(' ' || p.po_no, ''), v_lines);
  END LOOP;
  IF p.deleted_at IS NULL AND p.paid_direct > 0 THEN
    v_pay := jsonb_build_array(ledger_line('ap', p.paid_direct, 0, p.party_id), ledger_line('cash', 0, p.paid_direct));
  END IF;
  n := n + ledger_post(p.org_id, 'purchases', p.id, 'paid', coalesce(p.paid_direct_on, p.date), 'Purchase paid', v_pay);
  RETURN n;
END $$;
