UPDATE contacts SET label=lower(raw) WHERE raw IS NOT NULL AND label IS NULL;
