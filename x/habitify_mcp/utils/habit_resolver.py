"""Utility to resolve a habit by name or ID."""

from x.habitify_mcp.habitify_client import HabitifyClient, HabitifyError
from x.habitify_mcp.types import Habit, ResolvedHabit


def resolve_named_habit(habits: list[Habit], name: str) -> tuple[Habit, str]:
    """Select one exact or partial name match from a fetched habit list."""
    normalized_name = name.lower().strip()
    matches = [habit for habit in habits if normalized_name in habit.name.lower()]
    if not matches:
        raise HabitifyError(f'No habit found with name containing "{name}"')

    exact = next((habit for habit in matches if habit.name.lower() == normalized_name), None)
    if exact is not None:
        return exact, "exact"
    if len(matches) > 1:
        choices = ", ".join(f"{habit.name} ({habit.id})" for habit in matches[:5])
        raise HabitifyError(f'Multiple habits found matching "{name}": {choices}')
    return matches[0], "partial"


async def resolve_habit(client: HabitifyClient, id: str | None = None, name: str | None = None) -> ResolvedHabit:
    """Resolve a habit by name or ID.

    Raises HabitifyError if habit cannot be resolved.
    """
    if id:
        if not isinstance(id, str):
            raise HabitifyError("Habit ID must be a string.")
        return ResolvedHabit(habit_id=id if id.startswith("-") else f"-{id}")

    if not name:
        raise HabitifyError("Either id or name must be provided.")

    habit, match_type = resolve_named_habit(await client.get_habits(), name)
    return ResolvedHabit(habit_id=habit.id, habit_name=habit.name, match_type=match_type)
