WITH e AS (SELECT * FROM events WHERE session_id=$1),
 d AS (SELECT x.* FROM deliveries x JOIN e ON x.event_id=e.id),
 a AS (SELECT x.* FROM attempts x JOIN d ON x.delivery_id=d.id)
SELECT json_build_object(
 'events',coalesce((SELECT json_agg(t ORDER BY created,id) FROM (SELECT id,external_id,convert_from(raw,'UTF8')::json AS body,mode,created FROM e)t),'[]'),
 'deliveries',coalesce((SELECT json_agg(t ORDER BY created,id) FROM (SELECT id,event_id,parent,state,due,created FROM d)t),'[]'),
 'attempts',coalesce((SELECT json_agg(a ORDER BY started,delivery_id,n) FROM a),'[]'),
 'labels',coalesce((SELECT json_agg(t ORDER BY created,id) FROM (SELECT id,delivery_id,created FROM labels WHERE session_id=$1)t),'[]'),
 'acks',coalesce((SELECT json_agg(t ORDER BY created,id) FROM (SELECT k.id,event_id,status,k.created FROM acks k JOIN e ON k.event_id=e.id)t),'[]'))
