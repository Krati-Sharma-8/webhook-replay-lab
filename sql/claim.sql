SELECT d.id, e.id, e.session_id, e.raw, d.state,
 (SELECT count(*) FROM attempts a WHERE a.delivery_id=d.id)
FROM deliveries d JOIN events e ON e.id=d.event_id
WHERE (d.state IN ('queued','retry') AND d.due<=clock_timestamp())
   OR (d.state='running' AND d.lease<=clock_timestamp())
ORDER BY d.due,d.created
LIMIT 1 FOR UPDATE OF d SKIP LOCKED
