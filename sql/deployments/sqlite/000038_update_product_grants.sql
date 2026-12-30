-- 000038: the grants of a program that is not AutoDoc (docs/decisions/contract.md): one row a
-- grant, and one row a program for the count of the changes made to its grants. AutoDoc's own
-- grants stay in the lua.grants preference.
CREATE TABLE IF NOT EXISTS product_grant (
  product    TEXT NOT NULL,
  holder     TEXT NOT NULL,
  capability TEXT NOT NULL,
  PRIMARY KEY (product, holder, capability)
);

CREATE TABLE IF NOT EXISTS product_grant_rev (
  product TEXT PRIMARY KEY,
  rev     INTEGER NOT NULL
);
