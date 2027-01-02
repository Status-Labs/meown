package io.meown.state

import com.russhwolf.settings.Settings
import io.meown.api.Session
import io.meown.api.json

/** Where the sign-in is kept between launches. */
interface SessionStorage {
    var server: String
    var session: Session?

    /** The workspace the home screen shows. */
    var workspace: Long?
}

/** SharedPreferences on Android, NSUserDefaults on iOS. */
class SettingsSessionStorage(private val settings: Settings = Settings()) : SessionStorage {
    override var server: String
        get() = settings.getString(SERVER, "")
        set(v) = settings.putString(SERVER, v)

    override var session: Session?
        get() = settings.getStringOrNull(SESSION)?.let { runCatching { json.decodeFromString<Session>(it) }.getOrNull() }
        set(v) = if (v == null) settings.remove(SESSION) else settings.putString(SESSION, json.encodeToString(Session.serializer(), v))

    override var workspace: Long?
        get() = settings.getLongOrNull(WORKSPACE)
        set(v) = if (v == null) settings.remove(WORKSPACE) else settings.putLong(WORKSPACE, v)

    private companion object {
        const val SERVER = "meown.server"
        const val SESSION = "meown.session"
        const val WORKSPACE = "meown.workspace"
    }
}

class MemorySessionStorage(
    override var server: String = "",
    override var session: Session? = null,
    override var workspace: Long? = null,
) : SessionStorage
