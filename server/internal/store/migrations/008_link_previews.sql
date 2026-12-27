-- What the first link in a message leads to, shown under it. The image is our own copy.
CREATE TABLE link_previews (
    message_id  BIGINT PRIMARY KEY REFERENCES messages (id) ON DELETE CASCADE,
    url         TEXT NOT NULL,
    site        TEXT NOT NULL,
    title       TEXT NOT NULL,
    description TEXT NOT NULL,
    -- Show just the image: the link is a picture, or a GIF's page.
    image_only  BOOLEAN NOT NULL,
    -- Set together, if there is an image.
    image_key   TEXT,
    width       INT,
    height      INT
);
