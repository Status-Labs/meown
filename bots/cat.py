"""Listens to channel messages and acts through the REST API: reacts and replies."""
from meownbot import Bot

bot = Bot("catbot", "Cat")


@bot.on_message
def watch(ctx):
    text = ctx.text.lower()
    if "cat" in text or "meow" in text:
        bot.react(ctx.message["id"], "🐱")
    if text.strip() == "ping":
        ctx.reply("pong")


bot.run()
