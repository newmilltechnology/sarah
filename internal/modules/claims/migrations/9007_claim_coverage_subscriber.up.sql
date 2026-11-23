-- 9007 claim coverage subscriber: the policy holder when the client is not
-- (a parent, a spouse). The Client Record module does not hold this person;
-- the coverage does. Every column is P1. The block is required when the
-- relationship is not self and absent (every column NULL) when it is self;
-- optional parts (middle name, suffix, date of birth, second address line)
-- are NULL when not given, never the empty string. Text follows the 837's
-- element lengths, printable ASCII without the X12 separators * ~ : ^ and
-- without leading or trailing spaces. The table keeps its tenant policy and
-- its grant (no DELETE).
ALTER TABLE claim_coverages
    ADD COLUMN subscriber_family text
        CHECK (subscriber_family ~ '^[!-~]([ -~]{0,58}[!-~])?$' AND subscriber_family !~ '[*~:^]'),
    ADD COLUMN subscriber_given text
        CHECK (subscriber_given ~ '^[!-~]([ -~]{0,33}[!-~])?$' AND subscriber_given !~ '[*~:^]'),
    ADD COLUMN subscriber_middle text
        CHECK (subscriber_middle ~ '^[!-~]([ -~]{0,23}[!-~])?$' AND subscriber_middle !~ '[*~:^]'),
    ADD COLUMN subscriber_suffix text
        CHECK (subscriber_suffix ~ '^[!-~]([ -~]{0,8}[!-~])?$' AND subscriber_suffix !~ '[*~:^]'),
    ADD COLUMN subscriber_dob date,
    ADD COLUMN subscriber_sex text
        CHECK (subscriber_sex IN ('M', 'F', 'U')),
    ADD COLUMN subscriber_line1 text
        CHECK (subscriber_line1 ~ '^[!-~]([ -~]{0,53}[!-~])?$' AND subscriber_line1 !~ '[*~:^]'),
    ADD COLUMN subscriber_line2 text
        CHECK (subscriber_line2 ~ '^[!-~]([ -~]{0,53}[!-~])?$' AND subscriber_line2 !~ '[*~:^]'),
    ADD COLUMN subscriber_city text
        CHECK (subscriber_city ~ '^[!-~]([ -~]{0,28}[!-~])?$' AND subscriber_city !~ '[*~:^]'),
    ADD COLUMN subscriber_state text
        CHECK (subscriber_state IN ('AA', 'AE', 'AK', 'AL', 'AP', 'AR', 'AS', 'AZ', 'CA', 'CO', 'CT', 'DC',
            'DE', 'FL', 'FM', 'GA', 'GU', 'HI', 'IA', 'ID', 'IL', 'IN', 'KS', 'KY', 'LA', 'MA', 'MD', 'ME',
            'MH', 'MI', 'MN', 'MO', 'MP', 'MS', 'MT', 'NC', 'ND', 'NE', 'NH', 'NJ', 'NM', 'NV', 'NY', 'OH',
            'OK', 'OR', 'PA', 'PR', 'PW', 'RI', 'SC', 'SD', 'TN', 'TX', 'UT', 'VA', 'VI', 'VT', 'WA', 'WI',
            'WV', 'WY')),
    ADD COLUMN subscriber_zip text
        CHECK (subscriber_zip ~ '^[0-9]{5}([0-9]{4})?$'),
    ADD CONSTRAINT claim_coverages_subscriber_check CHECK (
        (relationship = 'self'
            AND subscriber_family IS NULL AND subscriber_given IS NULL AND subscriber_middle IS NULL
            AND subscriber_suffix IS NULL AND subscriber_dob IS NULL AND subscriber_sex IS NULL
            AND subscriber_line1 IS NULL AND subscriber_line2 IS NULL AND subscriber_city IS NULL
            AND subscriber_state IS NULL AND subscriber_zip IS NULL)
        OR
        (relationship <> 'self'
            AND subscriber_family IS NOT NULL AND subscriber_given IS NOT NULL
            AND subscriber_sex IS NOT NULL AND subscriber_line1 IS NOT NULL AND subscriber_city IS NOT NULL
            AND subscriber_state IS NOT NULL AND subscriber_zip IS NOT NULL)
    );
