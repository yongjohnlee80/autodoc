-- Undoes 000038_update_product_grants.sql: both tables go, and every program's grants with them.
DROP TABLE IF EXISTS product_grant_rev;
DROP TABLE IF EXISTS product_grant;
