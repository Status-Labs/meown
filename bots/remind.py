"""/remind 10m stretch: answers now, then posts again later through the REST API."""
import re

from meownbot import Bot

bot = Bot("remindbot", "Reminders")
UNITS = {"s": 1, "m": 60, "h": 3600}


@bot.command("remind", "Remind me later, e.g. /remind 10m stretch")
def remind(ctx):
    m = re.fullmatch(r"(\d+)\s*([smh])\s+(.+)", ctx.text.strip(), re.S)
    if not m:
        return "Try /remind 30s check the oven (units: s, m, h)"
    seconds = int(m[1]) * UNITS[m[2]]
    if seconds > 24 * 3600:
        return "I can only remember things for up to a day."
    who = ctx.user["username"]
    bot.later(seconds, bot.send, ctx.conversation_id, f"⏰ @{who}: {m[3]}")
    return f"OK @{who}, in {m[1]}{m[2]}: {m[3]}"


bot.run()
