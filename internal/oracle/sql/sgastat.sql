/* oracletop */
SELECT * FROM (SELECT pool, name, SUM(bytes) AS bytes FROM v$sgastat WHERE pool IS NOT NULL GROUP BY pool, name ORDER BY 3 DESC) WHERE ROWNUM <= 12
