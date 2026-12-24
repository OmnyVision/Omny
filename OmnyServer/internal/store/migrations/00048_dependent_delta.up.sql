-- Legacy polling read the latest numeric root in the preceding hour.
-- Only a direct, untransformed delta can reuse that value. Poll time is
-- not sample time, so never seed rate or throttling from this state.
INSERT INTO preprocessing_state(item_id,state_key,last_value,last_timestamp,version)
SELECT b.itemid,'dependent:delta',s.last_value,NULL,s.version
FROM preprocessing_state s
JOIN items b ON b.itemid=s.item_id
JOIN items a ON a.itemid=b.master_itemid
JOIN hosts h ON h.hostid=b.hostid
JOIN hosts ah ON ah.hostid=a.hostid
CROSS JOIN LATERAL (
    SELECT min(baseline) AS baseline FROM (
        SELECT clock,ns,value::text AS baseline FROM history
        WHERE a.value_type=0 AND itemid=a.itemid
          AND clock BETWEEN greatest(s.last_timestamp,0)-3600 AND s.last_timestamp
        UNION ALL
        SELECT clock,ns,value::text FROM history_uint
        WHERE a.value_type=3 AND itemid=a.itemid
          AND clock BETWEEN greatest(s.last_timestamp,0)-3600 AND s.last_timestamp
        ORDER BY clock DESC,ns DESC FETCH FIRST ROW WITH TIES
    ) latest HAVING min(baseline)=max(baseline)
) previous
WHERE s.state_key='delta' AND s.last_timestamp>=0 AND b.type=18 AND b.dependent_version=0
  AND b.status=0 AND a.status=0 AND h.status=0 AND ah.status=0
  AND coalesce(b.proxy_id,h.proxyid,0)=0
  AND a.type<>18 AND a.master_itemid IS NULL
  AND b.preprocessing->0->'type'='5'::jsonb AND b.preprocessing->1 IS NULL
  AND s.last_value=previous.baseline AND s.last_value NOT IN ('NaN','Infinity','-Infinity')
  AND NOT EXISTS (SELECT FROM dependent_work WHERE target_id=b.itemid)
ON CONFLICT (item_id,state_key) DO NOTHING;
