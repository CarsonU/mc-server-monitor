#!/bin/bash
# Restart minecraftsiem monitor after Minecraft server restart
# Schedule this in cron a few minutes after your server restart time

# Kill any existing minecraftsiem process
pkill -f minecraftsiem 2>/dev/null

# Wait a moment for processes to terminate
sleep 2

# start minecraftsiem
minecraftsiem

echo "minecraftsiem restarted in screen session 'minecraftsiem'"
