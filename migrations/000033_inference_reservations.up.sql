-- All amounts use integer microdollars; $15 = 15,000,000.
CREATE TABLE inference_budget_months (
 user_id uuid NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
 month date NOT NULL CHECK (extract(day FROM month)=1),
 PRIMARY KEY(user_id,month)
);
CREATE TABLE inference_reservations (
 user_id uuid NOT NULL REFERENCES profiles(id) ON DELETE CASCADE,
 invocation_id uuid NOT NULL,
 month date NOT NULL,
 request_hash text NOT NULL CHECK(length(request_hash)=64),
 model text NOT NULL CHECK(length(model)>0),
 price_version text NOT NULL CHECK(length(price_version)>0),
 reserved_microusd bigint NOT NULL CHECK(reserved_microusd>0),
 actual_microusd bigint CHECK(actual_microusd>=0),
 status text NOT NULL DEFAULT 'reserved' CHECK(status IN ('reserved','unknown','settled')),
 created_at timestamptz NOT NULL DEFAULT now(),
 settled_at timestamptz,
 PRIMARY KEY(user_id,invocation_id),
 FOREIGN KEY(user_id,month) REFERENCES inference_budget_months(user_id,month),
 CHECK((status='settled' AND actual_microusd IS NOT NULL AND settled_at IS NOT NULL)
    OR (status<>'settled' AND actual_microusd IS NULL AND settled_at IS NULL))
);
CREATE INDEX inference_reservations_month ON inference_reservations(user_id,month);
DO $$ DECLARE t text; BEGIN
 FOREACH t IN ARRAY ARRAY['inference_budget_months','inference_reservations'] LOOP
 EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY',t);
 EXECUTE format('ALTER TABLE %I FORCE ROW LEVEL SECURITY',t);
 EXECUTE format('CREATE POLICY %I ON %I FOR ALL USING(auth.uid()=user_id) WITH CHECK(auth.uid()=user_id)',t||'_owner',t);
 END LOOP;
END $$;
