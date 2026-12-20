# Read the login files first so a user-installed Claude binary remains on
# the original PATH behind the dispatcher. This file is for ordinary PTYs only.
if [ -r /etc/profile ]; then . /etc/profile; fi
if [ -r ~/.bash_profile ]; then . ~/.bash_profile
elif [ -r ~/.bash_login ]; then . ~/.bash_login
elif [ -r ~/.profile ]; then . ~/.profile
fi
export PATH="/usr/local/libexec/terminal-tools:$PATH"

# Keep this user-facing command local to the interactive shell. No exported
# function, installation under the product name or inherited management API.
cage() { /usr/local/libexec/terminal-tools/dispatch "$@"; }
