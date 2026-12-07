-- 0017: "today" and local dates in the org's time zone (TODO 27: maintenance used the DB server's CURRENT_DATE).
CREATE FUNCTION org_tz(org uuid) RETURNS text LANGUAGE sql STABLE AS
$$ SELECT co.timezone FROM orgs o JOIN countries co ON co.code = o.country_code WHERE o.id = org $$;
CREATE FUNCTION org_today(org uuid) RETURNS date LANGUAGE sql STABLE AS
$$ SELECT (now() AT TIME ZONE org_tz(org))::date $$;
