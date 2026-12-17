/* oracletop */
SELECT owner || '.' || object_name || NVL2(subobject_name, ':' || subobject_name, '') AS name
  FROM {objects} WHERE object_id = :1
