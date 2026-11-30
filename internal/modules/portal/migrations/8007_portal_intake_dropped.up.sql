-- 8007: intake moved to the forms module (plan v2): a clinic sends an
-- intake form as a forms.sign link, and its answers are a forms response.
-- The portal's own intake forms and submissions are dropped with their
-- data, which is synthetic only. Links of the old portal.intake purpose
-- stay, and open no page: their purpose is no longer registered.
DROP TABLE portal_submissions;
DROP TABLE portal_forms;
