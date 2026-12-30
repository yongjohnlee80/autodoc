-- 000038: the grants of a program that is not AutoDoc (docs/decisions/contract.md): one row a
-- grant, and one row a program for the count of the changes made to its grants. AutoDoc's own
-- grants stay in the lua.grants preference. Names compare byte for byte, as on SQLite.
CREATE TABLE IF NOT EXISTS product_grant (
    product    text COLLATE "C" NOT NULL,
    holder     text COLLATE "C" NOT NULL,
    capability text COLLATE "C" NOT NULL,
    PRIMARY KEY (product, holder, capability)
);

CREATE TABLE IF NOT EXISTS product_grant_rev (
    product text COLLATE "C" PRIMARY KEY,
    rev     bigint NOT NULL
);
