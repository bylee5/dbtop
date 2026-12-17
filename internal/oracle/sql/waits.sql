/* oracletop */
SELECT event, wait_class, total_waits, time_waited_micro, time_waited_micro_fg
  FROM v$system_event
