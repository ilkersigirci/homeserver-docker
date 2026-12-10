from copy import deepcopy

from lfx.custom.custom_component.component import Component
from lfx.io import Output
from lfx.schema.data import Data
from lfx.schema.message import Message
from lfx.schema.openai_responses_compat import input_file_ids


class ResponsesInput(Component):
    display_name = "Responses Input"
    description = "Read the Responses API input, file IDs, and caller instructions for this run."
    icon = "Paperclip"
    name = "ResponsesInput"

    inputs = []
    outputs = [
        Output(display_name="Input", name="input_data", method="read_input", group_outputs=True),
        Output(display_name="Instructions", name="instructions", method="read_instructions", group_outputs=True),
    ]

    def read_input(self) -> Data:
        input_value = deepcopy(self.ctx.get("responses_input", []))
        return Data(data={"input": input_value, "file_ids": input_file_ids(input_value)})

    def read_instructions(self) -> Message:
        return Message(text=self.ctx.get("responses_instructions", ""))
