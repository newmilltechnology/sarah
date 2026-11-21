-- 0018: an upload can be erased (a module's data deletion, such as a lease
-- ending): its sealed chunks are removed from disk and its row keeps only
-- ids, type, size and times, marked erased. The row itself stays.
ALTER TABLE uploads DROP CONSTRAINT uploads_status_check;
ALTER TABLE uploads ADD CONSTRAINT uploads_status_check
    CHECK (status IN ('pending', 'complete', 'abandoned', 'erased'));
