package io.meown.ui

import kotlinx.datetime.LocalDate
import kotlinx.datetime.LocalDateTime
import kotlinx.datetime.TimeZone
import kotlinx.datetime.TimeZoneContext
import kotlinx.datetime.daysUntil
import kotlinx.datetime.toLocalDateTime
import kotlin.time.Clock
import kotlin.time.Instant

private val MONTHS = listOf("Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec")
private val DAYS = listOf("Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday", "Sunday")

/** An RFC 3339 time from the server, in local time; null if it doesn't parse. */
fun localTime(iso: String, zone: TimeZone = TimeZoneContext.System.currentTimeZone()): LocalDateTime? =
    runCatching { Instant.parse(iso).toLocalDateTime(zone) }.getOrNull()

private fun today(zone: TimeZone) = Clock.System.now().toLocalDateTime(zone).date

private fun two(n: Int) = n.toString().padStart(2, '0')

/** "14:05" */
fun clock(t: LocalDateTime) = "${two(t.hour)}:${two(t.minute)}"

/** For the conversation list: "14:05" today, "Mon" this week, else "Dec 3". */
fun shortWhen(iso: String, zone: TimeZone = TimeZoneContext.System.currentTimeZone(), now: LocalDate = today(zone)): String {
    val t = localTime(iso, zone) ?: return ""
    val days = t.date.daysUntil(now)
    return when {
        days <= 0 -> clock(t)
        days < 7 -> DAYS[t.date.dayOfWeek.ordinal].take(3)
        else -> "${MONTHS[t.date.month.ordinal]} ${t.date.day}"
    }
}

/** For the line between days in a conversation: "Today", "Yesterday", "Monday, Dec 29", "Dec 3, 2025". */
fun dayLabel(date: LocalDate, now: LocalDate = today(TimeZoneContext.System.currentTimeZone())): String {
    val days = date.daysUntil(now)
    val md = "${MONTHS[date.month.ordinal]} ${date.day}"
    return when {
        days == 0 -> "Today"
        days == 1 -> "Yesterday"
        days in 2..6 -> "${DAYS[date.dayOfWeek.ordinal]}, $md"
        date.year == now.year -> md
        else -> "$md, ${date.year}"
    }
}
