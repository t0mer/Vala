CREATE TABLE requests (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    kind            TEXT    NOT NULL,
    external_id     INTEGER NOT NULL,
    title           TEXT    NOT NULL,
    year            INTEGER NOT NULL DEFAULT 0,
    service         TEXT    NOT NULL,
    item_id         TEXT    NOT NULL DEFAULT '',
    operation       TEXT    NOT NULL,
    scope           TEXT    NOT NULL DEFAULT '',
    season          INTEGER NOT NULL DEFAULT -1,
    label           TEXT    NOT NULL DEFAULT '',
    state           TEXT    NOT NULL,
    step            TEXT    NOT NULL DEFAULT '',
    requester_chat  INTEGER NOT NULL,
    requester_user  INTEGER NOT NULL,
    requester_name  TEXT    NOT NULL DEFAULT '',
    chat_title      TEXT    NOT NULL DEFAULT '',
    original_text   TEXT    NOT NULL DEFAULT '',
    lang            TEXT    NOT NULL,
    media           TEXT    NOT NULL,
    decline_reason  TEXT    NOT NULL DEFAULT '',
    approver_msg    INTEGER NOT NULL DEFAULT 0,
    approver_photo  INTEGER NOT NULL DEFAULT 0,
    requester_msg   INTEGER NOT NULL DEFAULT 0,
    progress_msg    INTEGER NOT NULL DEFAULT 0,
    progress_text   TEXT    NOT NULL DEFAULT '',
    progress_off    INTEGER NOT NULL DEFAULT 0,
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL,
    submitted_at    INTEGER NOT NULL DEFAULT 0,
    approved_at     INTEGER NOT NULL DEFAULT 0,
    closed_at       INTEGER NOT NULL DEFAULT 0,
    grabbed_at      INTEGER NOT NULL DEFAULT 0,
    checked_at      INTEGER NOT NULL DEFAULT 0,
    stuck_since     INTEGER NOT NULL DEFAULT 0,
    failures        INTEGER NOT NULL DEFAULT 0,
    last_error      TEXT    NOT NULL DEFAULT ''
);

CREATE UNIQUE INDEX requests_one_active ON requests (service, external_id, scope)
    WHERE state IN ('awaiting_approval', 'adding', 'searching', 'downloading', 'not_found', 'stuck', 'failed');
CREATE INDEX requests_state ON requests (state);

CREATE TABLE watchers (
    request_id INTEGER NOT NULL REFERENCES requests (id) ON DELETE CASCADE,
    chat_id    INTEGER NOT NULL,
    lang       TEXT    NOT NULL,
    PRIMARY KEY (request_id, chat_id)
);

CREATE TABLE actions (
    id         TEXT    PRIMARY KEY,
    request_id INTEGER NOT NULL DEFAULT 0,
    action     TEXT    NOT NULL,
    value      TEXT    NOT NULL DEFAULT '',
    user_id    INTEGER NOT NULL,
    expires_at INTEGER NOT NULL
);
CREATE INDEX actions_request ON actions (request_id);

CREATE TABLE outbox (
    key          TEXT    PRIMARY KEY,
    chat_id      INTEGER NOT NULL,
    payload      TEXT    NOT NULL,
    attempts     INTEGER NOT NULL DEFAULT 0,
    next_attempt INTEGER NOT NULL DEFAULT 0,
    created_at   INTEGER NOT NULL,
    sent_at      INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX outbox_due ON outbox (sent_at, next_attempt);

CREATE TABLE events (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    at         INTEGER NOT NULL,
    request_id INTEGER NOT NULL,
    user_id    INTEGER NOT NULL,
    event      TEXT    NOT NULL,
    detail     TEXT    NOT NULL DEFAULT ''
);

CREATE TABLE counters (
    day  TEXT    NOT NULL,
    name TEXT    NOT NULL,
    n    INTEGER NOT NULL,
    PRIMARY KEY (day, name)
);
