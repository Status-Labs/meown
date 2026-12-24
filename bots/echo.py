"""Slash commands only: /echo and /roll. The reply text is posted as the bot."""
import random

from meownbot import Bot

bot = Bot("echobot", "Echo")


@bot.command("echo", "Say it back")
def echo(ctx):
    return f"{ctx.user['display_name']} says: {ctx.text or '(nothing)'}"


@bot.command("roll", "Roll dice, e.g. /roll 2d6")
def roll(ctx):
    n, _, sides = (ctx.text.strip() or "1d6").partition("d")
    try:
        n, sides = int(n or 1), int(sides or 6)
    except ValueError:
        return "Try /roll 2d6"
    n, sides = max(1, min(n, 20)), max(2, min(sides, 1000))
    rolls = [random.randint(1, sides) for _ in range(n)]
    total = f" = {sum(rolls)}" if n > 1 else ""
    return f"🎲 {ctx.user['display_name']} rolled {n}d{sides}: {' + '.join(map(str, rolls))}{total}"


bot.run()
