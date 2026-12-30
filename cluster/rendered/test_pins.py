import pytest
import pytest_bazel

from cluster.rendered.pins import ConflictingPinsError, PinLineError, apply_pins, read_pins

_TAG = '    newTag: fake-old # {"$imagepolicy": "fake-ns:fake-image:tag"}'
_IMAGE = '          image: registry.example.invalid/fake:fake-old # {"$imagepolicy": "fake-ns:fake-image"}'


def test_tag_and_whole_image_markers_of_one_policy_are_separate_pins() -> None:
    assert read_pins([_TAG, _IMAGE]) == {
        "fake-ns:fake-image:tag": "fake-old",
        "fake-ns:fake-image": "registry.example.invalid/fake:fake-old",
    }


def test_apply_sets_known_pins_and_leaves_the_rest_of_the_file() -> None:
    content = f"images:\n{_TAG}\nother: fake-old\n{_IMAGE}"

    assert apply_pins(content, {"fake-ns:fake-image:tag": "fake-new"}) == (
        f'images:\n    newTag: fake-new # {{"$imagepolicy": "fake-ns:fake-image:tag"}}\nother: fake-old\n{_IMAGE}'
    )


def test_one_reference_with_two_values_is_rejected() -> None:
    with pytest.raises(ConflictingPinsError):
        read_pins([_TAG, _TAG.replace("fake-old", "fake-other")])


def test_marker_outside_a_pin_line_is_rejected() -> None:
    with pytest.raises(PinLineError):
        apply_pins("# see $imagepolicy markers\n", {})


if __name__ == "__main__":
    pytest_bazel.main()
