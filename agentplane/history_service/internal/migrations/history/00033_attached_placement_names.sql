-- +goose Up
-- ExactEnvironment.name is retiring; strict ProtoJSON readers reject unknown keys once it is
-- reserved, so stored attachments drop it first. Writers already omit it.
UPDATE thread_history_summary
SET attached = (attached::jsonb
    #- '{spec,placement,environmentHosted,environment,name}'
    #- '{spec,placement,environment_hosted,environment,name}'
    #- '{spec,placement,centralSamplerV1,executorEnvironment,name}'
    #- '{spec,placement,central_sampler_v1,executor_environment,name}')::json
WHERE attached::jsonb #> '{spec,placement}' IS NOT NULL;
