DROP TRIGGER sessions_ai_threads_delete ON sessions;
DROP TRIGGER traces_ai_threads_purge ON traces;
DROP TRIGGER traces_ai_threads_delete ON traces;
DROP FUNCTION delete_ai_threads_of_source();
DROP TABLE ai_thread_sources;
