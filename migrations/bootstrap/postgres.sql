-- ============================================================================
-- PostgreSQL 17 one-shot schema bootstrap snapshot.
-- Generated from the ordered incremental track migrations/postgres/040..044.
--
-- Use this file ONLY to initialize an EMPTY PostgreSQL 17 database (the
-- deployment image must provide citext, vector and pg_search):
--   psql -v ON_ERROR_STOP=1 -f migrations/bootstrap/postgres.sql
--
-- Existing databases must keep upgrading with the numbered incremental
-- migrations; do not run this snapshot against an already initialized database.
-- Whenever a new numbered migration is added, regenerate/update this snapshot
-- and run the bootstrap parity test.
-- ============================================================================

--
-- PostgreSQL database dump
--

-- Dumped from database version 17.12 (Debian 17.12-1.pgdg13+1)
-- Dumped by pg_dump version 17.5

SET statement_timeout = 0;
SET lock_timeout = 0;
SET idle_in_transaction_session_timeout = 0;
SET transaction_timeout = 0;
SET client_encoding = 'UTF8';
SET standard_conforming_strings = on;
SELECT pg_catalog.set_config('search_path', '', false);
SET check_function_bodies = false;
SET xmloption = content;
SET client_min_messages = warning;
SET row_security = off;

--
-- Name: paradedb; Type: SCHEMA; Schema: -; Owner: -
--

CREATE SCHEMA paradedb;


--
-- Name: vector; Type: EXTENSION; Schema: -; Owner: -
--

CREATE EXTENSION IF NOT EXISTS vector WITH SCHEMA public;


--
-- Name: pg_search; Type: EXTENSION; Schema: -; Owner: -
--

CREATE EXTENSION IF NOT EXISTS pg_search WITH SCHEMA paradedb;


--
-- Name: citext; Type: EXTENSION; Schema: -; Owner: -
--

CREATE EXTENSION IF NOT EXISTS citext WITH SCHEMA public;


--
-- Name: blowball_touch_update_time(); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.blowball_touch_update_time() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF NEW.update_time IS NOT DISTINCT FROM OLD.update_time
       AND NEW IS DISTINCT FROM OLD
       AND current_setting('blowball.suppress_update_time', true) IS DISTINCT FROM 'on' THEN
        NEW.update_time := date_trunc(TG_ARGV[0], CURRENT_TIMESTAMP);
    END IF;
    RETURN NEW;
END;
$$;


--
-- Name: sync_message_search_projection(); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.sync_message_search_projection() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    searchable boolean;
    owner_id varchar(36);
BEGIN
    IF TG_OP = 'DELETE' THEN
        DELETE FROM message_search_projection WHERE message_id = OLD.id;
        RETURN OLD;
    END IF;

    searchable := (
        ((NEW.role = 'user' AND NEW.agent = 'user' AND NEW.event_type = 'message')
         OR (NEW.role = 'assistant' AND NEW.agent = 'Confucius'
             AND NEW.event_type IN ('message', 'token')))
        AND COALESCE(NEW.run_id, '') = ''
        AND COALESCE(NEW.agent_instance_id, '') = ''
    );

    IF searchable THEN
        SELECT s.user_id INTO owner_id FROM sessions s WHERE s.session_id = NEW.session_id;
        IF owner_id IS NOT NULL THEN
            INSERT INTO message_search_projection
                (message_id, session_id, user_id, msg_time, content)
            VALUES (NEW.id, NEW.session_id, owner_id, NEW.msg_time, NEW.content)
            ON CONFLICT (message_id) DO UPDATE
            SET session_id = EXCLUDED.session_id,
                user_id = EXCLUDED.user_id,
                msg_time = EXCLUDED.msg_time,
                content = EXCLUDED.content;
        END IF;
    ELSE
        DELETE FROM message_search_projection WHERE message_id = NEW.id;
    END IF;
    RETURN NEW;
END;
$$;


--
-- Name: sync_scheduled_message_search_projection(); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.sync_scheduled_message_search_projection() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    searchable boolean;
    owner_id varchar(36);
    owner_task_id varchar(36);
BEGIN
    IF TG_OP = 'DELETE' THEN
        DELETE FROM scheduled_message_search_projection WHERE message_id = OLD.id;
        RETURN OLD;
    END IF;

    searchable := (
        ((NEW.role = 'user' AND NEW.agent = 'user' AND NEW.event_type = 'message')
         OR (NEW.role = 'assistant' AND NEW.agent = 'Confucius'
             AND NEW.event_type IN ('message', 'token')))
        AND COALESCE(NEW.run_id, '') = ''
        AND COALESCE(NEW.agent_instance_id, '') = ''
    );

    IF searchable THEN
        SELECT s.user_id, s.task_id INTO owner_id, owner_task_id
        FROM scheduled_sessions s WHERE s.session_id = NEW.session_id;
        IF owner_id IS NOT NULL THEN
            INSERT INTO scheduled_message_search_projection
                (message_id, session_id, user_id, task_id, msg_time, content)
            VALUES (NEW.id, NEW.session_id, owner_id, owner_task_id, NEW.msg_time, NEW.content)
            ON CONFLICT (message_id) DO UPDATE
            SET session_id = EXCLUDED.session_id,
                user_id = EXCLUDED.user_id,
                task_id = EXCLUDED.task_id,
                msg_time = EXCLUDED.msg_time,
                content = EXCLUDED.content;
        ELSE
            DELETE FROM scheduled_message_search_projection WHERE message_id = NEW.id;
        END IF;
    ELSE
        DELETE FROM scheduled_message_search_projection WHERE message_id = NEW.id;
    END IF;
    RETURN NEW;
END;
$$;


--
-- Name: sync_scheduled_session_search_projection(); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.sync_scheduled_session_search_projection() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    DELETE FROM scheduled_title_search_projection WHERE session_id = OLD.session_id;
    DELETE FROM scheduled_message_search_projection WHERE session_id = OLD.session_id;
    RETURN OLD;
END;
$$;


--
-- Name: sync_scheduled_task_search_projection(); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.sync_scheduled_task_search_projection() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        DELETE FROM scheduled_task_search_projection WHERE task_id = OLD.task_id;
        RETURN OLD;
    END IF;
    IF NEW.deleted_at IS NOT NULL THEN
        DELETE FROM scheduled_task_search_projection WHERE task_id = NEW.task_id;
        RETURN NEW;
    END IF;
    INSERT INTO scheduled_task_search_projection
        (task_id, user_id, update_time, name, prompt)
    VALUES (NEW.task_id, NEW.user_id, NEW.update_time, NEW.name, NEW.prompt)
    ON CONFLICT (task_id) DO UPDATE
    SET user_id = EXCLUDED.user_id,
        update_time = EXCLUDED.update_time,
        name = EXCLUDED.name,
        prompt = EXCLUDED.prompt;
    RETURN NEW;
END;
$$;


--
-- Name: sync_scheduled_title_search_projection(); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.sync_scheduled_title_search_projection() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    owner_id varchar(36);
    owner_task_id varchar(36);
BEGIN
    IF TG_OP = 'DELETE' THEN
        DELETE FROM scheduled_title_search_projection WHERE session_id = OLD.session_id;
        RETURN OLD;
    END IF;
    SELECT s.user_id, s.task_id INTO owner_id, owner_task_id
    FROM scheduled_sessions s WHERE s.session_id = NEW.session_id;
    IF owner_id IS NOT NULL THEN
        INSERT INTO scheduled_title_search_projection
            (session_id, user_id, task_id, title)
        VALUES (NEW.session_id, owner_id, owner_task_id, NEW.title)
        ON CONFLICT (session_id) DO UPDATE
        SET user_id = EXCLUDED.user_id,
            task_id = EXCLUDED.task_id,
            title = EXCLUDED.title;
    ELSE
        DELETE FROM scheduled_title_search_projection WHERE session_id = NEW.session_id;
    END IF;
    RETURN NEW;
END;
$$;


SET default_tablespace = '';

SET default_table_access_method = heap;

--
-- Name: attachments; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.attachments (
    id character varying(36) NOT NULL,
    user_id character varying(36) NOT NULL,
    session_id character varying(36),
    filename character varying(255) NOT NULL,
    mime character varying(64) NOT NULL,
    size bigint NOT NULL,
    message_id bigint,
    create_time timestamp(3) with time zone DEFAULT CURRENT_TIMESTAMP(3) NOT NULL
);
ALTER TABLE ONLY public.attachments ALTER COLUMN id SET (pg_attver=26880824);
ALTER TABLE ONLY public.attachments ALTER COLUMN user_id SET (pg_attver=26880824);
ALTER TABLE ONLY public.attachments ALTER COLUMN session_id SET (pg_attver=26880824);
ALTER TABLE ONLY public.attachments ALTER COLUMN filename SET (pg_attver=26880824);
ALTER TABLE ONLY public.attachments ALTER COLUMN mime SET (pg_attver=26880824);
ALTER TABLE ONLY public.attachments ALTER COLUMN size SET (pg_attver=26880824);
ALTER TABLE ONLY public.attachments ALTER COLUMN message_id SET (pg_attver=26880824);
ALTER TABLE ONLY public.attachments ALTER COLUMN create_time SET (pg_attver=26880824);


--
-- Name: attachments_deleted; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.attachments_deleted (
    id character varying(36) NOT NULL,
    user_id character varying(36) NOT NULL,
    session_id character varying(36),
    filename character varying(255) NOT NULL,
    mime character varying(64) NOT NULL,
    size bigint NOT NULL,
    message_id bigint,
    create_time timestamp(3) with time zone NOT NULL,
    deleted_at timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    deletion_id character varying(36) NOT NULL
);
ALTER TABLE ONLY public.attachments_deleted ALTER COLUMN id SET (pg_attver=26892464);
ALTER TABLE ONLY public.attachments_deleted ALTER COLUMN user_id SET (pg_attver=26892464);
ALTER TABLE ONLY public.attachments_deleted ALTER COLUMN session_id SET (pg_attver=26892464);
ALTER TABLE ONLY public.attachments_deleted ALTER COLUMN filename SET (pg_attver=26892464);
ALTER TABLE ONLY public.attachments_deleted ALTER COLUMN mime SET (pg_attver=26892464);
ALTER TABLE ONLY public.attachments_deleted ALTER COLUMN size SET (pg_attver=26892464);
ALTER TABLE ONLY public.attachments_deleted ALTER COLUMN message_id SET (pg_attver=26892464);
ALTER TABLE ONLY public.attachments_deleted ALTER COLUMN create_time SET (pg_attver=26892464);
ALTER TABLE ONLY public.attachments_deleted ALTER COLUMN deleted_at SET (pg_attver=26892464);
ALTER TABLE ONLY public.attachments_deleted ALTER COLUMN deletion_id SET (pg_attver=26892464);


--
-- Name: context_compactions; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.context_compactions (
    id bigint NOT NULL,
    session_id character varying(36) NOT NULL,
    user_id character varying(36) NOT NULL,
    trace_id character varying(36) NOT NULL,
    trigger_kind character varying(16) NOT NULL,
    trigger_tokens integer NOT NULL,
    content text NOT NULL,
    boundary_msg_time timestamp(3) with time zone NOT NULL,
    boundary_msg_index integer NOT NULL,
    boundary_msg_id bigint NOT NULL,
    anchor_json text,
    anchor_truncated boolean DEFAULT false NOT NULL,
    shadowed_tokens integer NOT NULL,
    summary_model character varying(128) NOT NULL,
    summary_prompt_tokens integer DEFAULT 0 NOT NULL,
    summary_completion_tokens integer DEFAULT 0 NOT NULL,
    retained_results_json text,
    measurement_basis character varying(24),
    pre_compaction_tokens integer,
    input_budget_tokens integer,
    post_compaction_tokens integer,
    retained_tail_messages integer,
    summary_strategy character varying(32),
    tool_summary_count integer,
    tool_activity_count integer,
    tool_activity_json text,
    create_time timestamp(3) with time zone DEFAULT CURRENT_TIMESTAMP(3) NOT NULL
);
ALTER TABLE ONLY public.context_compactions ALTER COLUMN id SET (pg_attver=26907440);
ALTER TABLE ONLY public.context_compactions ALTER COLUMN session_id SET (pg_attver=26907440);
ALTER TABLE ONLY public.context_compactions ALTER COLUMN user_id SET (pg_attver=26907440);
ALTER TABLE ONLY public.context_compactions ALTER COLUMN trace_id SET (pg_attver=26907440);
ALTER TABLE ONLY public.context_compactions ALTER COLUMN trigger_kind SET (pg_attver=26907440);
ALTER TABLE ONLY public.context_compactions ALTER COLUMN trigger_tokens SET (pg_attver=26907440);
ALTER TABLE ONLY public.context_compactions ALTER COLUMN content SET (pg_attver=26907440);
ALTER TABLE ONLY public.context_compactions ALTER COLUMN boundary_msg_time SET (pg_attver=26907440);
ALTER TABLE ONLY public.context_compactions ALTER COLUMN boundary_msg_index SET (pg_attver=26907440);
ALTER TABLE ONLY public.context_compactions ALTER COLUMN boundary_msg_id SET (pg_attver=26907440);
ALTER TABLE ONLY public.context_compactions ALTER COLUMN anchor_json SET (pg_attver=26907440);
ALTER TABLE ONLY public.context_compactions ALTER COLUMN anchor_truncated SET (pg_attver=26907440);
ALTER TABLE ONLY public.context_compactions ALTER COLUMN shadowed_tokens SET (pg_attver=26907440);
ALTER TABLE ONLY public.context_compactions ALTER COLUMN summary_model SET (pg_attver=26907440);
ALTER TABLE ONLY public.context_compactions ALTER COLUMN summary_prompt_tokens SET (pg_attver=26907440);
ALTER TABLE ONLY public.context_compactions ALTER COLUMN summary_completion_tokens SET (pg_attver=26907440);
ALTER TABLE ONLY public.context_compactions ALTER COLUMN retained_results_json SET (pg_attver=26907440);
ALTER TABLE ONLY public.context_compactions ALTER COLUMN measurement_basis SET (pg_attver=26907440);
ALTER TABLE ONLY public.context_compactions ALTER COLUMN pre_compaction_tokens SET (pg_attver=26907440);
ALTER TABLE ONLY public.context_compactions ALTER COLUMN input_budget_tokens SET (pg_attver=26907440);
ALTER TABLE ONLY public.context_compactions ALTER COLUMN post_compaction_tokens SET (pg_attver=26907440);
ALTER TABLE ONLY public.context_compactions ALTER COLUMN retained_tail_messages SET (pg_attver=26907440);
ALTER TABLE ONLY public.context_compactions ALTER COLUMN summary_strategy SET (pg_attver=26907440);
ALTER TABLE ONLY public.context_compactions ALTER COLUMN tool_summary_count SET (pg_attver=26907440);
ALTER TABLE ONLY public.context_compactions ALTER COLUMN tool_activity_count SET (pg_attver=26907440);
ALTER TABLE ONLY public.context_compactions ALTER COLUMN tool_activity_json SET (pg_attver=26907440);
ALTER TABLE ONLY public.context_compactions ALTER COLUMN create_time SET (pg_attver=26907440);


--
-- Name: context_compactions_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.context_compactions ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.context_compactions_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: file_versions; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.file_versions (
    id bigint NOT NULL,
    user_id character varying(64) NOT NULL,
    path character varying(1024) NOT NULL,
    version_id character varying(64) NOT NULL,
    size bigint NOT NULL,
    mime character varying(255) DEFAULT ''::character varying NOT NULL,
    sha256 character varying(64) NOT NULL,
    create_time timestamp(3) with time zone DEFAULT CURRENT_TIMESTAMP(3) NOT NULL
);
ALTER TABLE ONLY public.file_versions ALTER COLUMN id SET (pg_attver=26936952);
ALTER TABLE ONLY public.file_versions ALTER COLUMN user_id SET (pg_attver=26936952);
ALTER TABLE ONLY public.file_versions ALTER COLUMN path SET (pg_attver=26936952);
ALTER TABLE ONLY public.file_versions ALTER COLUMN version_id SET (pg_attver=26936952);
ALTER TABLE ONLY public.file_versions ALTER COLUMN size SET (pg_attver=26936952);
ALTER TABLE ONLY public.file_versions ALTER COLUMN mime SET (pg_attver=26936952);
ALTER TABLE ONLY public.file_versions ALTER COLUMN sha256 SET (pg_attver=26936952);
ALTER TABLE ONLY public.file_versions ALTER COLUMN create_time SET (pg_attver=26936952);


--
-- Name: file_versions_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.file_versions ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.file_versions_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: llm_raw_log; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.llm_raw_log (
    id bigint NOT NULL,
    call_id character varying(36) NOT NULL,
    seq integer NOT NULL,
    frame_index integer DEFAULT 0 NOT NULL,
    trace_id character varying(36) NOT NULL,
    session_id character varying(36) NOT NULL,
    user_id character varying(36) NOT NULL,
    agent character varying(32) NOT NULL,
    kind character varying(16) NOT NULL,
    model character varying(128) NOT NULL,
    finish_reason character varying(32) DEFAULT ''::character varying NOT NULL,
    http_status smallint DEFAULT 0 NOT NULL,
    duration_ms integer DEFAULT 0 NOT NULL,
    raw text NOT NULL,
    msg_time timestamp(3) with time zone DEFAULT CURRENT_TIMESTAMP(3) NOT NULL,
    update_time timestamp(3) with time zone DEFAULT CURRENT_TIMESTAMP(3) NOT NULL
);
ALTER TABLE ONLY public.llm_raw_log ALTER COLUMN id SET (pg_attver=26958856);
ALTER TABLE ONLY public.llm_raw_log ALTER COLUMN call_id SET (pg_attver=26958856);
ALTER TABLE ONLY public.llm_raw_log ALTER COLUMN seq SET (pg_attver=26958856);
ALTER TABLE ONLY public.llm_raw_log ALTER COLUMN frame_index SET (pg_attver=26958856);
ALTER TABLE ONLY public.llm_raw_log ALTER COLUMN trace_id SET (pg_attver=26958856);
ALTER TABLE ONLY public.llm_raw_log ALTER COLUMN session_id SET (pg_attver=26958856);
ALTER TABLE ONLY public.llm_raw_log ALTER COLUMN user_id SET (pg_attver=26958856);
ALTER TABLE ONLY public.llm_raw_log ALTER COLUMN agent SET (pg_attver=26958856);
ALTER TABLE ONLY public.llm_raw_log ALTER COLUMN kind SET (pg_attver=26958856);
ALTER TABLE ONLY public.llm_raw_log ALTER COLUMN model SET (pg_attver=26958856);
ALTER TABLE ONLY public.llm_raw_log ALTER COLUMN finish_reason SET (pg_attver=26958856);
ALTER TABLE ONLY public.llm_raw_log ALTER COLUMN http_status SET (pg_attver=26958856);
ALTER TABLE ONLY public.llm_raw_log ALTER COLUMN duration_ms SET (pg_attver=26958856);
ALTER TABLE ONLY public.llm_raw_log ALTER COLUMN raw SET (pg_attver=26958856);
ALTER TABLE ONLY public.llm_raw_log ALTER COLUMN msg_time SET (pg_attver=26958856);
ALTER TABLE ONLY public.llm_raw_log ALTER COLUMN update_time SET (pg_attver=26958856);


--
-- Name: llm_raw_log_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.llm_raw_log ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.llm_raw_log_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: message_search_projection; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.message_search_projection (
    message_id bigint NOT NULL,
    session_id character varying(36) NOT NULL,
    user_id character varying(36) NOT NULL,
    msg_time timestamp(3) with time zone NOT NULL,
    content text NOT NULL
);
ALTER TABLE ONLY public.message_search_projection ALTER COLUMN message_id SET (pg_attver=29696336);
ALTER TABLE ONLY public.message_search_projection ALTER COLUMN session_id SET (pg_attver=29696336);
ALTER TABLE ONLY public.message_search_projection ALTER COLUMN user_id SET (pg_attver=29696336);
ALTER TABLE ONLY public.message_search_projection ALTER COLUMN msg_time SET (pg_attver=29696336);
ALTER TABLE ONLY public.message_search_projection ALTER COLUMN content SET (pg_attver=29696336);


--
-- Name: messages; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.messages (
    id bigint NOT NULL,
    session_id character varying(36) NOT NULL,
    msg_time timestamp(3) with time zone DEFAULT CURRENT_TIMESTAMP(3) NOT NULL,
    agent character varying(32) NOT NULL,
    msg_index integer NOT NULL,
    tool_call_id character varying(64),
    role character varying(16),
    event_type character varying(16) DEFAULT 'token'::character varying NOT NULL,
    status character varying(16),
    content text NOT NULL,
    attachments_json text,
    reasoning_content text,
    trace_id character varying(36) NOT NULL,
    client_msg_id character varying(64),
    run_id character varying(64),
    agent_instance_id character varying(24),
    update_time timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL
);
ALTER TABLE ONLY public.messages ALTER COLUMN id SET (pg_attver=26987688);
ALTER TABLE ONLY public.messages ALTER COLUMN session_id SET (pg_attver=26987688);
ALTER TABLE ONLY public.messages ALTER COLUMN msg_time SET (pg_attver=26987688);
ALTER TABLE ONLY public.messages ALTER COLUMN agent SET (pg_attver=26987688);
ALTER TABLE ONLY public.messages ALTER COLUMN msg_index SET (pg_attver=26987688);
ALTER TABLE ONLY public.messages ALTER COLUMN tool_call_id SET (pg_attver=26987688);
ALTER TABLE ONLY public.messages ALTER COLUMN role SET (pg_attver=26987688);
ALTER TABLE ONLY public.messages ALTER COLUMN event_type SET (pg_attver=26987688);
ALTER TABLE ONLY public.messages ALTER COLUMN status SET (pg_attver=26987688);
ALTER TABLE ONLY public.messages ALTER COLUMN content SET (pg_attver=26987688);
ALTER TABLE ONLY public.messages ALTER COLUMN attachments_json SET (pg_attver=26987688);
ALTER TABLE ONLY public.messages ALTER COLUMN reasoning_content SET (pg_attver=26987688);
ALTER TABLE ONLY public.messages ALTER COLUMN trace_id SET (pg_attver=26987688);
ALTER TABLE ONLY public.messages ALTER COLUMN client_msg_id SET (pg_attver=26987688);
ALTER TABLE ONLY public.messages ALTER COLUMN run_id SET (pg_attver=26987688);
ALTER TABLE ONLY public.messages ALTER COLUMN agent_instance_id SET (pg_attver=26987688);
ALTER TABLE ONLY public.messages ALTER COLUMN update_time SET (pg_attver=26987688);


--
-- Name: messages_deleted; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.messages_deleted (
    id bigint NOT NULL,
    session_id character varying(36) NOT NULL,
    msg_time timestamp(3) with time zone DEFAULT CURRENT_TIMESTAMP(3) NOT NULL,
    agent character varying(32) NOT NULL,
    msg_index integer NOT NULL,
    role character varying(16),
    event_type character varying(16) DEFAULT 'token'::character varying NOT NULL,
    content text NOT NULL,
    attachments_json text,
    trace_id character varying(36) NOT NULL,
    update_time timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    deleted_at timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    deletion_id character varying(36) NOT NULL
);
ALTER TABLE ONLY public.messages_deleted ALTER COLUMN id SET (pg_attver=27011544);
ALTER TABLE ONLY public.messages_deleted ALTER COLUMN session_id SET (pg_attver=27011544);
ALTER TABLE ONLY public.messages_deleted ALTER COLUMN msg_time SET (pg_attver=27011544);
ALTER TABLE ONLY public.messages_deleted ALTER COLUMN agent SET (pg_attver=27011544);
ALTER TABLE ONLY public.messages_deleted ALTER COLUMN msg_index SET (pg_attver=27011544);
ALTER TABLE ONLY public.messages_deleted ALTER COLUMN role SET (pg_attver=27011544);
ALTER TABLE ONLY public.messages_deleted ALTER COLUMN event_type SET (pg_attver=27011544);
ALTER TABLE ONLY public.messages_deleted ALTER COLUMN content SET (pg_attver=27011544);
ALTER TABLE ONLY public.messages_deleted ALTER COLUMN attachments_json SET (pg_attver=27011544);
ALTER TABLE ONLY public.messages_deleted ALTER COLUMN trace_id SET (pg_attver=27011544);
ALTER TABLE ONLY public.messages_deleted ALTER COLUMN update_time SET (pg_attver=27011544);
ALTER TABLE ONLY public.messages_deleted ALTER COLUMN deleted_at SET (pg_attver=27011544);
ALTER TABLE ONLY public.messages_deleted ALTER COLUMN deletion_id SET (pg_attver=27011544);


--
-- Name: messages_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.messages ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.messages_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: model_catalog_entries; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.model_catalog_entries (
    name character varying(128) NOT NULL,
    display character varying(128) NOT NULL,
    base_url character varying(2048) DEFAULT ''::character varying NOT NULL,
    api_key character varying(512) DEFAULT ''::character varying NOT NULL,
    protocol character varying(32) DEFAULT ''::character varying NOT NULL,
    max_context_tokens integer NOT NULL,
    max_completion_tokens integer NOT NULL,
    thinking boolean NOT NULL,
    vision boolean DEFAULT false NOT NULL,
    length_continue_expand_step integer DEFAULT 0 NOT NULL,
    length_continue_max_retries integer DEFAULT 0 NOT NULL,
    sort_order integer DEFAULT 0 NOT NULL,
    default_reasoning_effort character varying(16) DEFAULT ''::character varying NOT NULL,
    CONSTRAINT chk_model_catalog_entries_completion CHECK ((max_completion_tokens > 0)),
    CONSTRAINT chk_model_catalog_entries_context CHECK ((max_context_tokens > 0)),
    CONSTRAINT chk_model_catalog_entries_continue_retries CHECK ((length_continue_max_retries >= 0)),
    CONSTRAINT chk_model_catalog_entries_continue_step CHECK ((length_continue_expand_step >= 0)),
    CONSTRAINT chk_model_catalog_entries_thinking CHECK ((thinking = ANY (ARRAY[true, false]))),
    CONSTRAINT chk_model_catalog_entries_vision CHECK ((vision = ANY (ARRAY[true, false])))
);
ALTER TABLE ONLY public.model_catalog_entries ALTER COLUMN name SET (pg_attver=27032240);
ALTER TABLE ONLY public.model_catalog_entries ALTER COLUMN display SET (pg_attver=27032240);
ALTER TABLE ONLY public.model_catalog_entries ALTER COLUMN base_url SET (pg_attver=27032240);
ALTER TABLE ONLY public.model_catalog_entries ALTER COLUMN api_key SET (pg_attver=27032240);
ALTER TABLE ONLY public.model_catalog_entries ALTER COLUMN protocol SET (pg_attver=27032240);
ALTER TABLE ONLY public.model_catalog_entries ALTER COLUMN max_context_tokens SET (pg_attver=27032240);
ALTER TABLE ONLY public.model_catalog_entries ALTER COLUMN max_completion_tokens SET (pg_attver=27032240);
ALTER TABLE ONLY public.model_catalog_entries ALTER COLUMN thinking SET (pg_attver=27032240);
ALTER TABLE ONLY public.model_catalog_entries ALTER COLUMN vision SET (pg_attver=27032240);
ALTER TABLE ONLY public.model_catalog_entries ALTER COLUMN length_continue_expand_step SET (pg_attver=27032240);
ALTER TABLE ONLY public.model_catalog_entries ALTER COLUMN length_continue_max_retries SET (pg_attver=27032240);
ALTER TABLE ONLY public.model_catalog_entries ALTER COLUMN sort_order SET (pg_attver=27032240);
ALTER TABLE ONLY public.model_catalog_entries ALTER COLUMN default_reasoning_effort SET (pg_attver=29905176);


--
-- Name: model_catalog_entry_efforts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.model_catalog_entry_efforts (
    model_name character varying(128) NOT NULL,
    effort character varying(16) NOT NULL
);
ALTER TABLE ONLY public.model_catalog_entry_efforts ALTER COLUMN model_name SET (pg_attver=29912840);
ALTER TABLE ONLY public.model_catalog_entry_efforts ALTER COLUMN effort SET (pg_attver=29912840);


--
-- Name: model_catalog_settings; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.model_catalog_settings (
    id smallint DEFAULT 1 NOT NULL,
    default_model character varying(128) DEFAULT ''::character varying NOT NULL,
    default_reasoning_effort character varying(16) DEFAULT ''::character varying NOT NULL,
    title_model character varying(128) DEFAULT ''::character varying NOT NULL,
    CONSTRAINT chk_model_catalog_settings_singleton CHECK ((id = 1))
);
ALTER TABLE ONLY public.model_catalog_settings ALTER COLUMN id SET (pg_attver=27060728);
ALTER TABLE ONLY public.model_catalog_settings ALTER COLUMN default_model SET (pg_attver=27060728);
ALTER TABLE ONLY public.model_catalog_settings ALTER COLUMN default_reasoning_effort SET (pg_attver=27060728);
ALTER TABLE ONLY public.model_catalog_settings ALTER COLUMN title_model SET (pg_attver=27060728);


--
-- Name: scheduled_attachments; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.scheduled_attachments (
    id character varying(36) NOT NULL,
    user_id character varying(36) NOT NULL,
    session_id character varying(36) NOT NULL,
    filename character varying(255) NOT NULL,
    mime character varying(64) NOT NULL,
    size bigint NOT NULL,
    message_id bigint,
    create_time timestamp(3) with time zone DEFAULT CURRENT_TIMESTAMP(3) NOT NULL
);
ALTER TABLE ONLY public.scheduled_attachments ALTER COLUMN id SET (pg_attver=27073504);
ALTER TABLE ONLY public.scheduled_attachments ALTER COLUMN user_id SET (pg_attver=27073504);
ALTER TABLE ONLY public.scheduled_attachments ALTER COLUMN session_id SET (pg_attver=27073504);
ALTER TABLE ONLY public.scheduled_attachments ALTER COLUMN filename SET (pg_attver=27073504);
ALTER TABLE ONLY public.scheduled_attachments ALTER COLUMN mime SET (pg_attver=27073504);
ALTER TABLE ONLY public.scheduled_attachments ALTER COLUMN size SET (pg_attver=27073504);
ALTER TABLE ONLY public.scheduled_attachments ALTER COLUMN message_id SET (pg_attver=27073504);
ALTER TABLE ONLY public.scheduled_attachments ALTER COLUMN create_time SET (pg_attver=27073504);


--
-- Name: scheduled_attachments_deleted; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.scheduled_attachments_deleted (
    id character varying(36) NOT NULL,
    user_id character varying(36) NOT NULL,
    session_id character varying(36) NOT NULL,
    filename character varying(255) NOT NULL,
    mime character varying(64) NOT NULL,
    size bigint NOT NULL,
    message_id bigint,
    create_time timestamp(3) with time zone NOT NULL,
    deleted_at timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    deletion_id character varying(36) NOT NULL
);
ALTER TABLE ONLY public.scheduled_attachments_deleted ALTER COLUMN id SET (pg_attver=27084000);
ALTER TABLE ONLY public.scheduled_attachments_deleted ALTER COLUMN user_id SET (pg_attver=27084000);
ALTER TABLE ONLY public.scheduled_attachments_deleted ALTER COLUMN session_id SET (pg_attver=27084000);
ALTER TABLE ONLY public.scheduled_attachments_deleted ALTER COLUMN filename SET (pg_attver=27084000);
ALTER TABLE ONLY public.scheduled_attachments_deleted ALTER COLUMN mime SET (pg_attver=27084000);
ALTER TABLE ONLY public.scheduled_attachments_deleted ALTER COLUMN size SET (pg_attver=27084000);
ALTER TABLE ONLY public.scheduled_attachments_deleted ALTER COLUMN message_id SET (pg_attver=27084000);
ALTER TABLE ONLY public.scheduled_attachments_deleted ALTER COLUMN create_time SET (pg_attver=27084000);
ALTER TABLE ONLY public.scheduled_attachments_deleted ALTER COLUMN deleted_at SET (pg_attver=27084000);
ALTER TABLE ONLY public.scheduled_attachments_deleted ALTER COLUMN deletion_id SET (pg_attver=27084000);


--
-- Name: scheduled_context_compactions; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.scheduled_context_compactions (
    id bigint NOT NULL,
    session_id character varying(36) NOT NULL,
    user_id character varying(36) NOT NULL,
    trace_id character varying(36) NOT NULL,
    trigger_kind character varying(16) NOT NULL,
    trigger_tokens integer NOT NULL,
    content text NOT NULL,
    boundary_msg_time timestamp(3) with time zone NOT NULL,
    boundary_msg_index integer NOT NULL,
    boundary_msg_id bigint NOT NULL,
    anchor_json text,
    anchor_truncated boolean DEFAULT false NOT NULL,
    shadowed_tokens integer NOT NULL,
    summary_model character varying(128) NOT NULL,
    summary_prompt_tokens integer DEFAULT 0 NOT NULL,
    summary_completion_tokens integer DEFAULT 0 NOT NULL,
    retained_results_json text,
    measurement_basis character varying(24),
    pre_compaction_tokens integer,
    input_budget_tokens integer,
    post_compaction_tokens integer,
    retained_tail_messages integer,
    summary_strategy character varying(32),
    tool_summary_count integer,
    tool_activity_count integer,
    tool_activity_json text,
    create_time timestamp(3) with time zone DEFAULT CURRENT_TIMESTAMP(3) NOT NULL
);
ALTER TABLE ONLY public.scheduled_context_compactions ALTER COLUMN id SET (pg_attver=27098456);
ALTER TABLE ONLY public.scheduled_context_compactions ALTER COLUMN session_id SET (pg_attver=27098456);
ALTER TABLE ONLY public.scheduled_context_compactions ALTER COLUMN user_id SET (pg_attver=27098456);
ALTER TABLE ONLY public.scheduled_context_compactions ALTER COLUMN trace_id SET (pg_attver=27098456);
ALTER TABLE ONLY public.scheduled_context_compactions ALTER COLUMN trigger_kind SET (pg_attver=27098456);
ALTER TABLE ONLY public.scheduled_context_compactions ALTER COLUMN trigger_tokens SET (pg_attver=27098456);
ALTER TABLE ONLY public.scheduled_context_compactions ALTER COLUMN content SET (pg_attver=27098456);
ALTER TABLE ONLY public.scheduled_context_compactions ALTER COLUMN boundary_msg_time SET (pg_attver=27098456);
ALTER TABLE ONLY public.scheduled_context_compactions ALTER COLUMN boundary_msg_index SET (pg_attver=27098456);
ALTER TABLE ONLY public.scheduled_context_compactions ALTER COLUMN boundary_msg_id SET (pg_attver=27098456);
ALTER TABLE ONLY public.scheduled_context_compactions ALTER COLUMN anchor_json SET (pg_attver=27098456);
ALTER TABLE ONLY public.scheduled_context_compactions ALTER COLUMN anchor_truncated SET (pg_attver=27098456);
ALTER TABLE ONLY public.scheduled_context_compactions ALTER COLUMN shadowed_tokens SET (pg_attver=27098456);
ALTER TABLE ONLY public.scheduled_context_compactions ALTER COLUMN summary_model SET (pg_attver=27098456);
ALTER TABLE ONLY public.scheduled_context_compactions ALTER COLUMN summary_prompt_tokens SET (pg_attver=27098456);
ALTER TABLE ONLY public.scheduled_context_compactions ALTER COLUMN summary_completion_tokens SET (pg_attver=27098456);
ALTER TABLE ONLY public.scheduled_context_compactions ALTER COLUMN retained_results_json SET (pg_attver=27098456);
ALTER TABLE ONLY public.scheduled_context_compactions ALTER COLUMN measurement_basis SET (pg_attver=27098456);
ALTER TABLE ONLY public.scheduled_context_compactions ALTER COLUMN pre_compaction_tokens SET (pg_attver=27098456);
ALTER TABLE ONLY public.scheduled_context_compactions ALTER COLUMN input_budget_tokens SET (pg_attver=27098456);
ALTER TABLE ONLY public.scheduled_context_compactions ALTER COLUMN post_compaction_tokens SET (pg_attver=27098456);
ALTER TABLE ONLY public.scheduled_context_compactions ALTER COLUMN retained_tail_messages SET (pg_attver=27098456);
ALTER TABLE ONLY public.scheduled_context_compactions ALTER COLUMN summary_strategy SET (pg_attver=27098456);
ALTER TABLE ONLY public.scheduled_context_compactions ALTER COLUMN tool_summary_count SET (pg_attver=27098456);
ALTER TABLE ONLY public.scheduled_context_compactions ALTER COLUMN tool_activity_count SET (pg_attver=27098456);
ALTER TABLE ONLY public.scheduled_context_compactions ALTER COLUMN tool_activity_json SET (pg_attver=27098456);
ALTER TABLE ONLY public.scheduled_context_compactions ALTER COLUMN create_time SET (pg_attver=27098456);


--
-- Name: scheduled_context_compactions_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.scheduled_context_compactions ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.scheduled_context_compactions_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: scheduled_execution_receipts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.scheduled_execution_receipts (
    occurrence_id character varying(36) NOT NULL,
    task_id character varying(36) NOT NULL,
    user_id character varying(36) NOT NULL,
    run_id character varying(36) NOT NULL,
    session_id character varying(36) NOT NULL,
    attempt_count integer NOT NULL,
    config_fingerprint character varying(64) NOT NULL,
    receipt_generation bigint DEFAULT 1 NOT NULL,
    status character varying(16) NOT NULL,
    reason character varying(64) DEFAULT ''::character varying NOT NULL,
    last_error text,
    runtime_attempts integer DEFAULT 0 NOT NULL,
    worker_generation character varying(96) DEFAULT ''::character varying NOT NULL,
    lease_until timestamp(3) without time zone,
    accepted_at timestamp(3) without time zone NOT NULL,
    start_intent_at timestamp(3) without time zone,
    started_at timestamp(3) without time zone,
    finished_at timestamp(3) without time zone,
    grant_generation bigint DEFAULT 0 NOT NULL,
    grant_deadline timestamp(3) without time zone,
    stop_proof_present boolean DEFAULT false NOT NULL,
    stop_proof_generation bigint DEFAULT 0 NOT NULL,
    stop_proof_kind character varying(32) DEFAULT ''::character varying NOT NULL,
    stop_proof_at timestamp(3) without time zone,
    create_time timestamp(3) with time zone DEFAULT CURRENT_TIMESTAMP(3) NOT NULL,
    update_time timestamp(3) with time zone DEFAULT CURRENT_TIMESTAMP(3) NOT NULL
);
ALTER TABLE ONLY public.scheduled_execution_receipts ALTER COLUMN occurrence_id SET (pg_attver=27125024);
ALTER TABLE ONLY public.scheduled_execution_receipts ALTER COLUMN task_id SET (pg_attver=27125024);
ALTER TABLE ONLY public.scheduled_execution_receipts ALTER COLUMN user_id SET (pg_attver=27125024);
ALTER TABLE ONLY public.scheduled_execution_receipts ALTER COLUMN run_id SET (pg_attver=27125024);
ALTER TABLE ONLY public.scheduled_execution_receipts ALTER COLUMN session_id SET (pg_attver=27125024);
ALTER TABLE ONLY public.scheduled_execution_receipts ALTER COLUMN attempt_count SET (pg_attver=27125024);
ALTER TABLE ONLY public.scheduled_execution_receipts ALTER COLUMN config_fingerprint SET (pg_attver=27125024);
ALTER TABLE ONLY public.scheduled_execution_receipts ALTER COLUMN receipt_generation SET (pg_attver=27125024);
ALTER TABLE ONLY public.scheduled_execution_receipts ALTER COLUMN status SET (pg_attver=27125024);
ALTER TABLE ONLY public.scheduled_execution_receipts ALTER COLUMN reason SET (pg_attver=27125024);
ALTER TABLE ONLY public.scheduled_execution_receipts ALTER COLUMN last_error SET (pg_attver=27125024);
ALTER TABLE ONLY public.scheduled_execution_receipts ALTER COLUMN runtime_attempts SET (pg_attver=27125024);
ALTER TABLE ONLY public.scheduled_execution_receipts ALTER COLUMN worker_generation SET (pg_attver=27125024);
ALTER TABLE ONLY public.scheduled_execution_receipts ALTER COLUMN lease_until SET (pg_attver=27125024);
ALTER TABLE ONLY public.scheduled_execution_receipts ALTER COLUMN accepted_at SET (pg_attver=27125024);
ALTER TABLE ONLY public.scheduled_execution_receipts ALTER COLUMN start_intent_at SET (pg_attver=27125024);
ALTER TABLE ONLY public.scheduled_execution_receipts ALTER COLUMN started_at SET (pg_attver=27125024);
ALTER TABLE ONLY public.scheduled_execution_receipts ALTER COLUMN finished_at SET (pg_attver=27125024);
ALTER TABLE ONLY public.scheduled_execution_receipts ALTER COLUMN grant_generation SET (pg_attver=27125024);
ALTER TABLE ONLY public.scheduled_execution_receipts ALTER COLUMN grant_deadline SET (pg_attver=27125024);
ALTER TABLE ONLY public.scheduled_execution_receipts ALTER COLUMN stop_proof_present SET (pg_attver=27125024);
ALTER TABLE ONLY public.scheduled_execution_receipts ALTER COLUMN stop_proof_generation SET (pg_attver=27125024);
ALTER TABLE ONLY public.scheduled_execution_receipts ALTER COLUMN stop_proof_kind SET (pg_attver=27125024);
ALTER TABLE ONLY public.scheduled_execution_receipts ALTER COLUMN stop_proof_at SET (pg_attver=27125024);
ALTER TABLE ONLY public.scheduled_execution_receipts ALTER COLUMN create_time SET (pg_attver=27125024);
ALTER TABLE ONLY public.scheduled_execution_receipts ALTER COLUMN update_time SET (pg_attver=27125024);


--
-- Name: scheduled_message_search_projection; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.scheduled_message_search_projection (
    message_id bigint NOT NULL,
    session_id character varying(36) NOT NULL,
    user_id character varying(36) NOT NULL,
    task_id character varying(36) NOT NULL,
    msg_time timestamp(3) with time zone NOT NULL,
    content text NOT NULL
);
ALTER TABLE ONLY public.scheduled_message_search_projection ALTER COLUMN message_id SET (pg_attver=29781440);
ALTER TABLE ONLY public.scheduled_message_search_projection ALTER COLUMN session_id SET (pg_attver=29781440);
ALTER TABLE ONLY public.scheduled_message_search_projection ALTER COLUMN user_id SET (pg_attver=29781440);
ALTER TABLE ONLY public.scheduled_message_search_projection ALTER COLUMN task_id SET (pg_attver=29781440);
ALTER TABLE ONLY public.scheduled_message_search_projection ALTER COLUMN msg_time SET (pg_attver=29781440);
ALTER TABLE ONLY public.scheduled_message_search_projection ALTER COLUMN content SET (pg_attver=29781440);


--
-- Name: scheduled_messages; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.scheduled_messages (
    id bigint NOT NULL,
    session_id character varying(36) NOT NULL,
    msg_time timestamp(3) with time zone DEFAULT CURRENT_TIMESTAMP(3) NOT NULL,
    agent character varying(32) NOT NULL,
    msg_index integer NOT NULL,
    tool_call_id character varying(64),
    role character varying(16),
    event_type character varying(16) DEFAULT 'token'::character varying NOT NULL,
    status character varying(16),
    content text NOT NULL,
    attachments_json text,
    reasoning_content text,
    trace_id character varying(36) NOT NULL,
    client_msg_id character varying(64),
    run_id character varying(64),
    agent_instance_id character varying(24),
    update_time timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL
);
ALTER TABLE ONLY public.scheduled_messages ALTER COLUMN id SET (pg_attver=27159632);
ALTER TABLE ONLY public.scheduled_messages ALTER COLUMN session_id SET (pg_attver=27159632);
ALTER TABLE ONLY public.scheduled_messages ALTER COLUMN msg_time SET (pg_attver=27159632);
ALTER TABLE ONLY public.scheduled_messages ALTER COLUMN agent SET (pg_attver=27159632);
ALTER TABLE ONLY public.scheduled_messages ALTER COLUMN msg_index SET (pg_attver=27159632);
ALTER TABLE ONLY public.scheduled_messages ALTER COLUMN tool_call_id SET (pg_attver=27159632);
ALTER TABLE ONLY public.scheduled_messages ALTER COLUMN role SET (pg_attver=27159632);
ALTER TABLE ONLY public.scheduled_messages ALTER COLUMN event_type SET (pg_attver=27159632);
ALTER TABLE ONLY public.scheduled_messages ALTER COLUMN status SET (pg_attver=27159632);
ALTER TABLE ONLY public.scheduled_messages ALTER COLUMN content SET (pg_attver=27159632);
ALTER TABLE ONLY public.scheduled_messages ALTER COLUMN attachments_json SET (pg_attver=27159632);
ALTER TABLE ONLY public.scheduled_messages ALTER COLUMN reasoning_content SET (pg_attver=27159632);
ALTER TABLE ONLY public.scheduled_messages ALTER COLUMN trace_id SET (pg_attver=27159632);
ALTER TABLE ONLY public.scheduled_messages ALTER COLUMN client_msg_id SET (pg_attver=27159632);
ALTER TABLE ONLY public.scheduled_messages ALTER COLUMN run_id SET (pg_attver=27159632);
ALTER TABLE ONLY public.scheduled_messages ALTER COLUMN agent_instance_id SET (pg_attver=27159632);
ALTER TABLE ONLY public.scheduled_messages ALTER COLUMN update_time SET (pg_attver=27159632);


--
-- Name: scheduled_messages_deleted; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.scheduled_messages_deleted (
    id bigint NOT NULL,
    session_id character varying(36) NOT NULL,
    msg_time timestamp(3) with time zone DEFAULT CURRENT_TIMESTAMP(3) NOT NULL,
    agent character varying(32) NOT NULL,
    msg_index integer NOT NULL,
    role character varying(16),
    event_type character varying(16) DEFAULT 'token'::character varying NOT NULL,
    content text NOT NULL,
    attachments_json text,
    trace_id character varying(36) NOT NULL,
    update_time timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    deleted_at timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    deletion_id character varying(36) NOT NULL
);
ALTER TABLE ONLY public.scheduled_messages_deleted ALTER COLUMN id SET (pg_attver=27185456);
ALTER TABLE ONLY public.scheduled_messages_deleted ALTER COLUMN session_id SET (pg_attver=27185456);
ALTER TABLE ONLY public.scheduled_messages_deleted ALTER COLUMN msg_time SET (pg_attver=27185456);
ALTER TABLE ONLY public.scheduled_messages_deleted ALTER COLUMN agent SET (pg_attver=27185456);
ALTER TABLE ONLY public.scheduled_messages_deleted ALTER COLUMN msg_index SET (pg_attver=27185456);
ALTER TABLE ONLY public.scheduled_messages_deleted ALTER COLUMN role SET (pg_attver=27185456);
ALTER TABLE ONLY public.scheduled_messages_deleted ALTER COLUMN event_type SET (pg_attver=27185456);
ALTER TABLE ONLY public.scheduled_messages_deleted ALTER COLUMN content SET (pg_attver=27185456);
ALTER TABLE ONLY public.scheduled_messages_deleted ALTER COLUMN attachments_json SET (pg_attver=27185456);
ALTER TABLE ONLY public.scheduled_messages_deleted ALTER COLUMN trace_id SET (pg_attver=27185456);
ALTER TABLE ONLY public.scheduled_messages_deleted ALTER COLUMN update_time SET (pg_attver=27185456);
ALTER TABLE ONLY public.scheduled_messages_deleted ALTER COLUMN deleted_at SET (pg_attver=27185456);
ALTER TABLE ONLY public.scheduled_messages_deleted ALTER COLUMN deletion_id SET (pg_attver=27185456);


--
-- Name: scheduled_messages_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.scheduled_messages ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.scheduled_messages_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: scheduled_resource_drafts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.scheduled_resource_drafts (
    task_id character varying(36) NOT NULL,
    user_id character varying(36) NOT NULL,
    draft_revision bigint DEFAULT 0 NOT NULL,
    generation character varying(64) DEFAULT ''::character varying NOT NULL,
    update_time timestamp(3) with time zone DEFAULT CURRENT_TIMESTAMP(3) NOT NULL,
    create_time timestamp(3) with time zone DEFAULT CURRENT_TIMESTAMP(3) NOT NULL
);
ALTER TABLE ONLY public.scheduled_resource_drafts ALTER COLUMN task_id SET (pg_attver=27206288);
ALTER TABLE ONLY public.scheduled_resource_drafts ALTER COLUMN user_id SET (pg_attver=27206288);
ALTER TABLE ONLY public.scheduled_resource_drafts ALTER COLUMN draft_revision SET (pg_attver=27206288);
ALTER TABLE ONLY public.scheduled_resource_drafts ALTER COLUMN generation SET (pg_attver=27206288);
ALTER TABLE ONLY public.scheduled_resource_drafts ALTER COLUMN update_time SET (pg_attver=27206288);
ALTER TABLE ONLY public.scheduled_resource_drafts ALTER COLUMN create_time SET (pg_attver=27206288);


--
-- Name: scheduled_resource_versions; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.scheduled_resource_versions (
    task_id character varying(36) NOT NULL,
    resource_revision bigint NOT NULL,
    user_id character varying(36) NOT NULL,
    manifest_hash character varying(64) NOT NULL,
    file_count integer NOT NULL,
    total_bytes bigint NOT NULL,
    manifest_json text NOT NULL,
    request_id character varying(64) NOT NULL,
    create_time timestamp(3) with time zone DEFAULT CURRENT_TIMESTAMP(3) NOT NULL
);
ALTER TABLE ONLY public.scheduled_resource_versions ALTER COLUMN task_id SET (pg_attver=27218576);
ALTER TABLE ONLY public.scheduled_resource_versions ALTER COLUMN resource_revision SET (pg_attver=27218576);
ALTER TABLE ONLY public.scheduled_resource_versions ALTER COLUMN user_id SET (pg_attver=27218576);
ALTER TABLE ONLY public.scheduled_resource_versions ALTER COLUMN manifest_hash SET (pg_attver=27218576);
ALTER TABLE ONLY public.scheduled_resource_versions ALTER COLUMN file_count SET (pg_attver=27218576);
ALTER TABLE ONLY public.scheduled_resource_versions ALTER COLUMN total_bytes SET (pg_attver=27218576);
ALTER TABLE ONLY public.scheduled_resource_versions ALTER COLUMN manifest_json SET (pg_attver=27218576);
ALTER TABLE ONLY public.scheduled_resource_versions ALTER COLUMN request_id SET (pg_attver=27218576);
ALTER TABLE ONLY public.scheduled_resource_versions ALTER COLUMN create_time SET (pg_attver=27218576);


--
-- Name: scheduled_sessions; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.scheduled_sessions (
    session_id character varying(36) NOT NULL,
    user_id character varying(36) NOT NULL,
    task_id character varying(36) NOT NULL,
    occurrence_id character varying(36) NOT NULL,
    run_id character varying(36) NOT NULL,
    trace_id character varying(36) NOT NULL,
    context_compacted boolean DEFAULT false NOT NULL,
    update_time timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    create_time timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    result_viewed boolean
);
ALTER TABLE ONLY public.scheduled_sessions ALTER COLUMN session_id SET (pg_attver=27237000);
ALTER TABLE ONLY public.scheduled_sessions ALTER COLUMN user_id SET (pg_attver=27237000);
ALTER TABLE ONLY public.scheduled_sessions ALTER COLUMN task_id SET (pg_attver=27237000);
ALTER TABLE ONLY public.scheduled_sessions ALTER COLUMN occurrence_id SET (pg_attver=27237000);
ALTER TABLE ONLY public.scheduled_sessions ALTER COLUMN run_id SET (pg_attver=27237000);
ALTER TABLE ONLY public.scheduled_sessions ALTER COLUMN trace_id SET (pg_attver=27237000);
ALTER TABLE ONLY public.scheduled_sessions ALTER COLUMN context_compacted SET (pg_attver=27237000);
ALTER TABLE ONLY public.scheduled_sessions ALTER COLUMN update_time SET (pg_attver=27237000);
ALTER TABLE ONLY public.scheduled_sessions ALTER COLUMN create_time SET (pg_attver=27237000);
ALTER TABLE ONLY public.scheduled_sessions ALTER COLUMN result_viewed SET (pg_attver=29903912);


--
-- Name: scheduled_sessions_deleted; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.scheduled_sessions_deleted (
    session_id character varying(36) NOT NULL,
    user_id character varying(36) NOT NULL,
    task_id character varying(36) NOT NULL,
    occurrence_id character varying(36) NOT NULL,
    run_id character varying(36) NOT NULL,
    trace_id character varying(36) NOT NULL,
    context_compacted boolean DEFAULT false NOT NULL,
    update_time timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    create_time timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    deleted_at timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    deletion_id character varying(36) NOT NULL,
    result_viewed boolean
);
ALTER TABLE ONLY public.scheduled_sessions_deleted ALTER COLUMN session_id SET (pg_attver=27249016);
ALTER TABLE ONLY public.scheduled_sessions_deleted ALTER COLUMN user_id SET (pg_attver=27249016);
ALTER TABLE ONLY public.scheduled_sessions_deleted ALTER COLUMN task_id SET (pg_attver=27249016);
ALTER TABLE ONLY public.scheduled_sessions_deleted ALTER COLUMN occurrence_id SET (pg_attver=27249016);
ALTER TABLE ONLY public.scheduled_sessions_deleted ALTER COLUMN run_id SET (pg_attver=27249016);
ALTER TABLE ONLY public.scheduled_sessions_deleted ALTER COLUMN trace_id SET (pg_attver=27249016);
ALTER TABLE ONLY public.scheduled_sessions_deleted ALTER COLUMN context_compacted SET (pg_attver=27249016);
ALTER TABLE ONLY public.scheduled_sessions_deleted ALTER COLUMN update_time SET (pg_attver=27249016);
ALTER TABLE ONLY public.scheduled_sessions_deleted ALTER COLUMN create_time SET (pg_attver=27249016);
ALTER TABLE ONLY public.scheduled_sessions_deleted ALTER COLUMN deleted_at SET (pg_attver=27249016);
ALTER TABLE ONLY public.scheduled_sessions_deleted ALTER COLUMN deletion_id SET (pg_attver=27249016);
ALTER TABLE ONLY public.scheduled_sessions_deleted ALTER COLUMN result_viewed SET (pg_attver=29904544);


--
-- Name: scheduled_subagent_instances; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.scheduled_subagent_instances (
    id bigint NOT NULL,
    session_id character varying(36) NOT NULL,
    agent_instance_id character varying(24) NOT NULL,
    parent_instance_id character varying(24),
    depth integer NOT NULL,
    name character varying(128) NOT NULL,
    system_prompt text NOT NULL,
    tools_json jsonb,
    latest_run_id character varying(64),
    create_time timestamp(3) with time zone DEFAULT CURRENT_TIMESTAMP(3) NOT NULL,
    update_time timestamp(3) with time zone DEFAULT CURRENT_TIMESTAMP(3) NOT NULL
);
ALTER TABLE ONLY public.scheduled_subagent_instances ALTER COLUMN id SET (pg_attver=27266624);
ALTER TABLE ONLY public.scheduled_subagent_instances ALTER COLUMN session_id SET (pg_attver=27266624);
ALTER TABLE ONLY public.scheduled_subagent_instances ALTER COLUMN agent_instance_id SET (pg_attver=27266624);
ALTER TABLE ONLY public.scheduled_subagent_instances ALTER COLUMN parent_instance_id SET (pg_attver=27266624);
ALTER TABLE ONLY public.scheduled_subagent_instances ALTER COLUMN depth SET (pg_attver=27266624);
ALTER TABLE ONLY public.scheduled_subagent_instances ALTER COLUMN name SET (pg_attver=27266624);
ALTER TABLE ONLY public.scheduled_subagent_instances ALTER COLUMN system_prompt SET (pg_attver=27266624);
ALTER TABLE ONLY public.scheduled_subagent_instances ALTER COLUMN tools_json SET (pg_attver=27266624);
ALTER TABLE ONLY public.scheduled_subagent_instances ALTER COLUMN latest_run_id SET (pg_attver=27266624);
ALTER TABLE ONLY public.scheduled_subagent_instances ALTER COLUMN create_time SET (pg_attver=27266624);
ALTER TABLE ONLY public.scheduled_subagent_instances ALTER COLUMN update_time SET (pg_attver=27266624);


--
-- Name: scheduled_subagent_instances_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.scheduled_subagent_instances ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.scheduled_subagent_instances_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: scheduled_subagent_runs; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.scheduled_subagent_runs (
    id bigint NOT NULL,
    session_id character varying(36) NOT NULL,
    agent_instance_id character varying(24) NOT NULL,
    run_id character varying(64) NOT NULL,
    previous_run_id character varying(64),
    run_no integer DEFAULT 1 NOT NULL,
    parent_instance_id character varying(24),
    depth integer NOT NULL,
    name character varying(128) NOT NULL,
    tools_json jsonb,
    status character varying(16) NOT NULL,
    snapshot_kind character varying(16) DEFAULT 'delta'::character varying NOT NULL,
    resume_eligible boolean DEFAULT true NOT NULL,
    base_message_count integer DEFAULT 0 NOT NULL,
    message_count integer DEFAULT 0 NOT NULL,
    context_message_count integer DEFAULT 0 NOT NULL,
    context_bytes integer DEFAULT 0 NOT NULL,
    messages_json jsonb NOT NULL,
    started_at timestamp(3) with time zone DEFAULT CURRENT_TIMESTAMP(3) NOT NULL,
    finished_at timestamp(3) with time zone DEFAULT CURRENT_TIMESTAMP(3) NOT NULL,
    create_time timestamp(3) with time zone DEFAULT CURRENT_TIMESTAMP(3) NOT NULL,
    update_time timestamp(3) with time zone DEFAULT CURRENT_TIMESTAMP(3) NOT NULL
);
ALTER TABLE ONLY public.scheduled_subagent_runs ALTER COLUMN id SET (pg_attver=27289152);
ALTER TABLE ONLY public.scheduled_subagent_runs ALTER COLUMN session_id SET (pg_attver=27289152);
ALTER TABLE ONLY public.scheduled_subagent_runs ALTER COLUMN agent_instance_id SET (pg_attver=27289152);
ALTER TABLE ONLY public.scheduled_subagent_runs ALTER COLUMN run_id SET (pg_attver=27289152);
ALTER TABLE ONLY public.scheduled_subagent_runs ALTER COLUMN previous_run_id SET (pg_attver=27289152);
ALTER TABLE ONLY public.scheduled_subagent_runs ALTER COLUMN run_no SET (pg_attver=27289152);
ALTER TABLE ONLY public.scheduled_subagent_runs ALTER COLUMN parent_instance_id SET (pg_attver=27289152);
ALTER TABLE ONLY public.scheduled_subagent_runs ALTER COLUMN depth SET (pg_attver=27289152);
ALTER TABLE ONLY public.scheduled_subagent_runs ALTER COLUMN name SET (pg_attver=27289152);
ALTER TABLE ONLY public.scheduled_subagent_runs ALTER COLUMN tools_json SET (pg_attver=27289152);
ALTER TABLE ONLY public.scheduled_subagent_runs ALTER COLUMN status SET (pg_attver=27289152);
ALTER TABLE ONLY public.scheduled_subagent_runs ALTER COLUMN snapshot_kind SET (pg_attver=27289152);
ALTER TABLE ONLY public.scheduled_subagent_runs ALTER COLUMN resume_eligible SET (pg_attver=27289152);
ALTER TABLE ONLY public.scheduled_subagent_runs ALTER COLUMN base_message_count SET (pg_attver=27289152);
ALTER TABLE ONLY public.scheduled_subagent_runs ALTER COLUMN message_count SET (pg_attver=27289152);
ALTER TABLE ONLY public.scheduled_subagent_runs ALTER COLUMN context_message_count SET (pg_attver=27289152);
ALTER TABLE ONLY public.scheduled_subagent_runs ALTER COLUMN context_bytes SET (pg_attver=27289152);
ALTER TABLE ONLY public.scheduled_subagent_runs ALTER COLUMN messages_json SET (pg_attver=27289152);
ALTER TABLE ONLY public.scheduled_subagent_runs ALTER COLUMN started_at SET (pg_attver=27289152);
ALTER TABLE ONLY public.scheduled_subagent_runs ALTER COLUMN finished_at SET (pg_attver=27289152);
ALTER TABLE ONLY public.scheduled_subagent_runs ALTER COLUMN create_time SET (pg_attver=27289152);
ALTER TABLE ONLY public.scheduled_subagent_runs ALTER COLUMN update_time SET (pg_attver=27289152);


--
-- Name: scheduled_subagent_runs_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.scheduled_subagent_runs ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.scheduled_subagent_runs_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: scheduled_task_runs; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.scheduled_task_runs (
    id bigint NOT NULL,
    occurrence_id character varying(36) NOT NULL,
    task_id character varying(36) NOT NULL,
    user_id character varying(36) NOT NULL,
    revision bigint NOT NULL,
    snapshot_json text NOT NULL,
    resource_revision bigint DEFAULT 0 NOT NULL,
    manifest_hash character varying(64) DEFAULT ''::character varying NOT NULL,
    scheduled_for timestamp(3) without time zone NOT NULL,
    run_id character varying(36) NOT NULL,
    session_id character varying(36) NOT NULL,
    session_mode character varying(16) NOT NULL,
    session_source character varying(32) DEFAULT 'scheduled'::character varying NOT NULL,
    status character varying(16) NOT NULL,
    reason character varying(64) DEFAULT ''::character varying NOT NULL,
    claim_token character varying(36) DEFAULT ''::character varying NOT NULL,
    lease_until timestamp(3) without time zone,
    attempt_count integer DEFAULT 0 NOT NULL,
    next_attempt_at timestamp(3) without time zone,
    grant_generation bigint DEFAULT 0 NOT NULL,
    grant_started_at timestamp(3) without time zone,
    grant_deadline timestamp(3) without time zone,
    runtime_worker_generation character varying(96) DEFAULT ''::character varying NOT NULL,
    receipt_generation bigint DEFAULT 0 NOT NULL,
    started_at timestamp(3) without time zone,
    finished_at timestamp(3) without time zone,
    terminal_receipt_generation bigint DEFAULT 0 NOT NULL,
    last_error text,
    update_time timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    create_time timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL
);
ALTER TABLE ONLY public.scheduled_task_runs ALTER COLUMN id SET (pg_attver=27321896);
ALTER TABLE ONLY public.scheduled_task_runs ALTER COLUMN occurrence_id SET (pg_attver=27321896);
ALTER TABLE ONLY public.scheduled_task_runs ALTER COLUMN task_id SET (pg_attver=27321896);
ALTER TABLE ONLY public.scheduled_task_runs ALTER COLUMN user_id SET (pg_attver=27321896);
ALTER TABLE ONLY public.scheduled_task_runs ALTER COLUMN revision SET (pg_attver=27321896);
ALTER TABLE ONLY public.scheduled_task_runs ALTER COLUMN snapshot_json SET (pg_attver=27321896);
ALTER TABLE ONLY public.scheduled_task_runs ALTER COLUMN resource_revision SET (pg_attver=27321896);
ALTER TABLE ONLY public.scheduled_task_runs ALTER COLUMN manifest_hash SET (pg_attver=27321896);
ALTER TABLE ONLY public.scheduled_task_runs ALTER COLUMN scheduled_for SET (pg_attver=27321896);
ALTER TABLE ONLY public.scheduled_task_runs ALTER COLUMN run_id SET (pg_attver=27321896);
ALTER TABLE ONLY public.scheduled_task_runs ALTER COLUMN session_id SET (pg_attver=27321896);
ALTER TABLE ONLY public.scheduled_task_runs ALTER COLUMN session_mode SET (pg_attver=27321896);
ALTER TABLE ONLY public.scheduled_task_runs ALTER COLUMN session_source SET (pg_attver=27321896);
ALTER TABLE ONLY public.scheduled_task_runs ALTER COLUMN status SET (pg_attver=27321896);
ALTER TABLE ONLY public.scheduled_task_runs ALTER COLUMN reason SET (pg_attver=27321896);
ALTER TABLE ONLY public.scheduled_task_runs ALTER COLUMN claim_token SET (pg_attver=27321896);
ALTER TABLE ONLY public.scheduled_task_runs ALTER COLUMN lease_until SET (pg_attver=27321896);
ALTER TABLE ONLY public.scheduled_task_runs ALTER COLUMN attempt_count SET (pg_attver=27321896);
ALTER TABLE ONLY public.scheduled_task_runs ALTER COLUMN next_attempt_at SET (pg_attver=27321896);
ALTER TABLE ONLY public.scheduled_task_runs ALTER COLUMN grant_generation SET (pg_attver=27321896);
ALTER TABLE ONLY public.scheduled_task_runs ALTER COLUMN grant_started_at SET (pg_attver=27321896);
ALTER TABLE ONLY public.scheduled_task_runs ALTER COLUMN grant_deadline SET (pg_attver=27321896);
ALTER TABLE ONLY public.scheduled_task_runs ALTER COLUMN runtime_worker_generation SET (pg_attver=27321896);
ALTER TABLE ONLY public.scheduled_task_runs ALTER COLUMN receipt_generation SET (pg_attver=27321896);
ALTER TABLE ONLY public.scheduled_task_runs ALTER COLUMN started_at SET (pg_attver=27321896);
ALTER TABLE ONLY public.scheduled_task_runs ALTER COLUMN finished_at SET (pg_attver=27321896);
ALTER TABLE ONLY public.scheduled_task_runs ALTER COLUMN terminal_receipt_generation SET (pg_attver=27321896);
ALTER TABLE ONLY public.scheduled_task_runs ALTER COLUMN last_error SET (pg_attver=27321896);
ALTER TABLE ONLY public.scheduled_task_runs ALTER COLUMN update_time SET (pg_attver=27321896);
ALTER TABLE ONLY public.scheduled_task_runs ALTER COLUMN create_time SET (pg_attver=27321896);


--
-- Name: scheduled_task_runs_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.scheduled_task_runs ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.scheduled_task_runs_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: scheduled_task_search_projection; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.scheduled_task_search_projection (
    task_id character varying(36) NOT NULL,
    user_id character varying(36) NOT NULL,
    update_time timestamp with time zone NOT NULL,
    name character varying(255) NOT NULL,
    prompt text NOT NULL
);
ALTER TABLE ONLY public.scheduled_task_search_projection ALTER COLUMN task_id SET (pg_attver=29754032);
ALTER TABLE ONLY public.scheduled_task_search_projection ALTER COLUMN user_id SET (pg_attver=29754032);
ALTER TABLE ONLY public.scheduled_task_search_projection ALTER COLUMN update_time SET (pg_attver=29754032);
ALTER TABLE ONLY public.scheduled_task_search_projection ALTER COLUMN name SET (pg_attver=29754032);
ALTER TABLE ONLY public.scheduled_task_search_projection ALTER COLUMN prompt SET (pg_attver=29754032);


--
-- Name: scheduled_tasks; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.scheduled_tasks (
    task_id character varying(36) NOT NULL,
    user_id character varying(36) NOT NULL,
    name character varying(255) NOT NULL,
    prompt text NOT NULL,
    schedule_type character varying(8) NOT NULL,
    run_at timestamp(3) without time zone,
    cron_expression character varying(128) DEFAULT ''::character varying NOT NULL,
    timezone character varying(64) NOT NULL,
    session_mode character varying(16) DEFAULT 'new'::character varying NOT NULL,
    session_id character varying(36),
    model character varying(64) DEFAULT ''::character varying NOT NULL,
    reasoning_effort character varying(16) DEFAULT ''::character varying NOT NULL,
    resource_revision bigint DEFAULT 0 NOT NULL,
    manifest_hash character varying(64) DEFAULT ''::character varying NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    next_run_at timestamp(3) without time zone,
    revision bigint DEFAULT 1 NOT NULL,
    paused_reason character varying(64) DEFAULT ''::character varying NOT NULL,
    execution_hold_occurrence_id character varying(36),
    blocked_reason character varying(64) DEFAULT ''::character varying NOT NULL,
    deleted_at timestamp(3) without time zone,
    update_time timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    create_time timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL
);
ALTER TABLE ONLY public.scheduled_tasks ALTER COLUMN task_id SET (pg_attver=27361488);
ALTER TABLE ONLY public.scheduled_tasks ALTER COLUMN user_id SET (pg_attver=27361488);
ALTER TABLE ONLY public.scheduled_tasks ALTER COLUMN name SET (pg_attver=27361488);
ALTER TABLE ONLY public.scheduled_tasks ALTER COLUMN prompt SET (pg_attver=27361488);
ALTER TABLE ONLY public.scheduled_tasks ALTER COLUMN schedule_type SET (pg_attver=27361488);
ALTER TABLE ONLY public.scheduled_tasks ALTER COLUMN run_at SET (pg_attver=27361488);
ALTER TABLE ONLY public.scheduled_tasks ALTER COLUMN cron_expression SET (pg_attver=27361488);
ALTER TABLE ONLY public.scheduled_tasks ALTER COLUMN timezone SET (pg_attver=27361488);
ALTER TABLE ONLY public.scheduled_tasks ALTER COLUMN session_mode SET (pg_attver=27361488);
ALTER TABLE ONLY public.scheduled_tasks ALTER COLUMN session_id SET (pg_attver=27361488);
ALTER TABLE ONLY public.scheduled_tasks ALTER COLUMN model SET (pg_attver=27361488);
ALTER TABLE ONLY public.scheduled_tasks ALTER COLUMN reasoning_effort SET (pg_attver=27361488);
ALTER TABLE ONLY public.scheduled_tasks ALTER COLUMN resource_revision SET (pg_attver=27361488);
ALTER TABLE ONLY public.scheduled_tasks ALTER COLUMN manifest_hash SET (pg_attver=27361488);
ALTER TABLE ONLY public.scheduled_tasks ALTER COLUMN enabled SET (pg_attver=27361488);
ALTER TABLE ONLY public.scheduled_tasks ALTER COLUMN next_run_at SET (pg_attver=27361488);
ALTER TABLE ONLY public.scheduled_tasks ALTER COLUMN revision SET (pg_attver=27361488);
ALTER TABLE ONLY public.scheduled_tasks ALTER COLUMN paused_reason SET (pg_attver=27361488);
ALTER TABLE ONLY public.scheduled_tasks ALTER COLUMN execution_hold_occurrence_id SET (pg_attver=27361488);
ALTER TABLE ONLY public.scheduled_tasks ALTER COLUMN blocked_reason SET (pg_attver=27361488);
ALTER TABLE ONLY public.scheduled_tasks ALTER COLUMN deleted_at SET (pg_attver=27361488);
ALTER TABLE ONLY public.scheduled_tasks ALTER COLUMN update_time SET (pg_attver=27361488);
ALTER TABLE ONLY public.scheduled_tasks ALTER COLUMN create_time SET (pg_attver=27361488);


--
-- Name: scheduled_title_search_projection; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.scheduled_title_search_projection (
    session_id character varying(36) NOT NULL,
    user_id character varying(36) NOT NULL,
    task_id character varying(36) NOT NULL,
    title character varying(128) NOT NULL
);
ALTER TABLE ONLY public.scheduled_title_search_projection ALTER COLUMN session_id SET (pg_attver=29773056);
ALTER TABLE ONLY public.scheduled_title_search_projection ALTER COLUMN user_id SET (pg_attver=29773056);
ALTER TABLE ONLY public.scheduled_title_search_projection ALTER COLUMN task_id SET (pg_attver=29773056);
ALTER TABLE ONLY public.scheduled_title_search_projection ALTER COLUMN title SET (pg_attver=29773056);


--
-- Name: scheduled_titles; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.scheduled_titles (
    session_id character varying(36) NOT NULL,
    title character varying(128) NOT NULL,
    trace_id character varying(36) NOT NULL,
    is_manual boolean DEFAULT false NOT NULL,
    update_time timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    create_time timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL
);
ALTER TABLE ONLY public.scheduled_titles ALTER COLUMN session_id SET (pg_attver=27402480);
ALTER TABLE ONLY public.scheduled_titles ALTER COLUMN title SET (pg_attver=27402480);
ALTER TABLE ONLY public.scheduled_titles ALTER COLUMN trace_id SET (pg_attver=27402480);
ALTER TABLE ONLY public.scheduled_titles ALTER COLUMN is_manual SET (pg_attver=27402480);
ALTER TABLE ONLY public.scheduled_titles ALTER COLUMN update_time SET (pg_attver=27402480);
ALTER TABLE ONLY public.scheduled_titles ALTER COLUMN create_time SET (pg_attver=27402480);


--
-- Name: scheduled_titles_deleted; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.scheduled_titles_deleted (
    session_id character varying(36) NOT NULL,
    title character varying(128) NOT NULL,
    trace_id character varying(36) NOT NULL,
    update_time timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    create_time timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    deleted_at timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    deletion_id character varying(36) NOT NULL
);
ALTER TABLE ONLY public.scheduled_titles_deleted ALTER COLUMN session_id SET (pg_attver=27413448);
ALTER TABLE ONLY public.scheduled_titles_deleted ALTER COLUMN title SET (pg_attver=27413448);
ALTER TABLE ONLY public.scheduled_titles_deleted ALTER COLUMN trace_id SET (pg_attver=27413448);
ALTER TABLE ONLY public.scheduled_titles_deleted ALTER COLUMN update_time SET (pg_attver=27413448);
ALTER TABLE ONLY public.scheduled_titles_deleted ALTER COLUMN create_time SET (pg_attver=27413448);
ALTER TABLE ONLY public.scheduled_titles_deleted ALTER COLUMN deleted_at SET (pg_attver=27413448);
ALTER TABLE ONLY public.scheduled_titles_deleted ALTER COLUMN deletion_id SET (pg_attver=27413448);


--
-- Name: scheduled_tool_calls; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.scheduled_tool_calls (
    id bigint NOT NULL,
    session_id character varying(36) NOT NULL,
    turn_id character varying(36) NOT NULL,
    tool_call_id character varying(64) NOT NULL,
    name character varying(128) NOT NULL,
    arguments text NOT NULL,
    result text,
    status character varying(16) DEFAULT 'pending'::character varying NOT NULL,
    create_time timestamp(3) with time zone DEFAULT CURRENT_TIMESTAMP(3) NOT NULL,
    update_time timestamp(3) with time zone DEFAULT CURRENT_TIMESTAMP(3) NOT NULL
);
ALTER TABLE ONLY public.scheduled_tool_calls ALTER COLUMN id SET (pg_attver=27428264);
ALTER TABLE ONLY public.scheduled_tool_calls ALTER COLUMN session_id SET (pg_attver=27428264);
ALTER TABLE ONLY public.scheduled_tool_calls ALTER COLUMN turn_id SET (pg_attver=27428264);
ALTER TABLE ONLY public.scheduled_tool_calls ALTER COLUMN tool_call_id SET (pg_attver=27428264);
ALTER TABLE ONLY public.scheduled_tool_calls ALTER COLUMN name SET (pg_attver=27428264);
ALTER TABLE ONLY public.scheduled_tool_calls ALTER COLUMN arguments SET (pg_attver=27428264);
ALTER TABLE ONLY public.scheduled_tool_calls ALTER COLUMN result SET (pg_attver=27428264);
ALTER TABLE ONLY public.scheduled_tool_calls ALTER COLUMN status SET (pg_attver=27428264);
ALTER TABLE ONLY public.scheduled_tool_calls ALTER COLUMN create_time SET (pg_attver=27428264);
ALTER TABLE ONLY public.scheduled_tool_calls ALTER COLUMN update_time SET (pg_attver=27428264);


--
-- Name: scheduled_tool_calls_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.scheduled_tool_calls ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.scheduled_tool_calls_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: scheduled_turn_usage; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.scheduled_turn_usage (
    id bigint NOT NULL,
    session_id character varying(36) NOT NULL,
    trace_id character varying(36) NOT NULL,
    user_id character varying(36) NOT NULL,
    usage_json text NOT NULL,
    total_tokens integer NOT NULL,
    model character varying(64),
    context_tokens integer DEFAULT 0 NOT NULL,
    created_at timestamp(3) with time zone DEFAULT CURRENT_TIMESTAMP(3) NOT NULL
);
ALTER TABLE ONLY public.scheduled_turn_usage ALTER COLUMN id SET (pg_attver=27451624);
ALTER TABLE ONLY public.scheduled_turn_usage ALTER COLUMN session_id SET (pg_attver=27451624);
ALTER TABLE ONLY public.scheduled_turn_usage ALTER COLUMN trace_id SET (pg_attver=27451624);
ALTER TABLE ONLY public.scheduled_turn_usage ALTER COLUMN user_id SET (pg_attver=27451624);
ALTER TABLE ONLY public.scheduled_turn_usage ALTER COLUMN usage_json SET (pg_attver=27451624);
ALTER TABLE ONLY public.scheduled_turn_usage ALTER COLUMN total_tokens SET (pg_attver=27451624);
ALTER TABLE ONLY public.scheduled_turn_usage ALTER COLUMN model SET (pg_attver=27451624);
ALTER TABLE ONLY public.scheduled_turn_usage ALTER COLUMN context_tokens SET (pg_attver=27451624);
ALTER TABLE ONLY public.scheduled_turn_usage ALTER COLUMN created_at SET (pg_attver=27451624);


--
-- Name: scheduled_turn_usage_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.scheduled_turn_usage ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.scheduled_turn_usage_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: sessions; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.sessions (
    session_id character varying(36) NOT NULL,
    user_id character varying(36) NOT NULL,
    trace_id character varying(36) NOT NULL,
    context_compacted boolean DEFAULT false NOT NULL,
    update_time timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    create_time timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    converted_from_scheduled_session_id character varying(36),
    last_model character varying(128),
    last_reasoning_effort character varying(16),
    last_output_format character varying(8),
    last_cite_sources boolean DEFAULT false NOT NULL
);
ALTER TABLE ONLY public.sessions ALTER COLUMN session_id SET (pg_attver=27470320);
ALTER TABLE ONLY public.sessions ALTER COLUMN user_id SET (pg_attver=27470320);
ALTER TABLE ONLY public.sessions ALTER COLUMN trace_id SET (pg_attver=27470320);
ALTER TABLE ONLY public.sessions ALTER COLUMN context_compacted SET (pg_attver=27470320);
ALTER TABLE ONLY public.sessions ALTER COLUMN update_time SET (pg_attver=27470320);
ALTER TABLE ONLY public.sessions ALTER COLUMN create_time SET (pg_attver=27470320);
ALTER TABLE ONLY public.sessions ALTER COLUMN converted_from_scheduled_session_id SET (pg_attver=27470320);
ALTER TABLE ONLY public.sessions ALTER COLUMN last_model SET (pg_attver=27470320);
ALTER TABLE ONLY public.sessions ALTER COLUMN last_reasoning_effort SET (pg_attver=27470320);
ALTER TABLE ONLY public.sessions ALTER COLUMN last_output_format SET (pg_attver=27470320);
ALTER TABLE ONLY public.sessions ALTER COLUMN last_cite_sources SET (pg_attver=27470320);


--
-- Name: sessions_deleted; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.sessions_deleted (
    session_id character varying(36) NOT NULL,
    user_id character varying(36) NOT NULL,
    trace_id character varying(36) NOT NULL,
    update_time timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    create_time timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    deleted_at timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    deletion_id character varying(36) NOT NULL,
    converted_from_scheduled_session_id character varying(36),
    last_model character varying(128),
    last_reasoning_effort character varying(16),
    last_output_format character varying(8),
    last_cite_sources boolean DEFAULT false NOT NULL
);
ALTER TABLE ONLY public.sessions_deleted ALTER COLUMN session_id SET (pg_attver=27487848);
ALTER TABLE ONLY public.sessions_deleted ALTER COLUMN user_id SET (pg_attver=27487848);
ALTER TABLE ONLY public.sessions_deleted ALTER COLUMN trace_id SET (pg_attver=27487848);
ALTER TABLE ONLY public.sessions_deleted ALTER COLUMN update_time SET (pg_attver=27487848);
ALTER TABLE ONLY public.sessions_deleted ALTER COLUMN create_time SET (pg_attver=27487848);
ALTER TABLE ONLY public.sessions_deleted ALTER COLUMN deleted_at SET (pg_attver=27487848);
ALTER TABLE ONLY public.sessions_deleted ALTER COLUMN deletion_id SET (pg_attver=27487848);
ALTER TABLE ONLY public.sessions_deleted ALTER COLUMN converted_from_scheduled_session_id SET (pg_attver=27487848);
ALTER TABLE ONLY public.sessions_deleted ALTER COLUMN last_model SET (pg_attver=27487848);
ALTER TABLE ONLY public.sessions_deleted ALTER COLUMN last_reasoning_effort SET (pg_attver=27487848);
ALTER TABLE ONLY public.sessions_deleted ALTER COLUMN last_output_format SET (pg_attver=27487848);
ALTER TABLE ONLY public.sessions_deleted ALTER COLUMN last_cite_sources SET (pg_attver=27487848);


--
-- Name: subagent_instances; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.subagent_instances (
    id bigint NOT NULL,
    session_id character varying(36) NOT NULL,
    agent_instance_id character varying(24) NOT NULL,
    parent_instance_id character varying(24),
    depth integer NOT NULL,
    name character varying(128) NOT NULL,
    system_prompt text NOT NULL,
    tools_json jsonb,
    latest_run_id character varying(64),
    create_time timestamp(3) with time zone DEFAULT CURRENT_TIMESTAMP(3) NOT NULL,
    update_time timestamp(3) with time zone DEFAULT CURRENT_TIMESTAMP(3) NOT NULL
);
ALTER TABLE ONLY public.subagent_instances ALTER COLUMN id SET (pg_attver=27505784);
ALTER TABLE ONLY public.subagent_instances ALTER COLUMN session_id SET (pg_attver=27505784);
ALTER TABLE ONLY public.subagent_instances ALTER COLUMN agent_instance_id SET (pg_attver=27505784);
ALTER TABLE ONLY public.subagent_instances ALTER COLUMN parent_instance_id SET (pg_attver=27505784);
ALTER TABLE ONLY public.subagent_instances ALTER COLUMN depth SET (pg_attver=27505784);
ALTER TABLE ONLY public.subagent_instances ALTER COLUMN name SET (pg_attver=27505784);
ALTER TABLE ONLY public.subagent_instances ALTER COLUMN system_prompt SET (pg_attver=27505784);
ALTER TABLE ONLY public.subagent_instances ALTER COLUMN tools_json SET (pg_attver=27505784);
ALTER TABLE ONLY public.subagent_instances ALTER COLUMN latest_run_id SET (pg_attver=27505784);
ALTER TABLE ONLY public.subagent_instances ALTER COLUMN create_time SET (pg_attver=27505784);
ALTER TABLE ONLY public.subagent_instances ALTER COLUMN update_time SET (pg_attver=27505784);


--
-- Name: subagent_instances_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.subagent_instances ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.subagent_instances_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: subagent_runs; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.subagent_runs (
    id bigint NOT NULL,
    session_id character varying(36) NOT NULL,
    agent_instance_id character varying(24) NOT NULL,
    run_id character varying(64) NOT NULL,
    previous_run_id character varying(64),
    run_no integer DEFAULT 1 NOT NULL,
    parent_instance_id character varying(24),
    depth integer NOT NULL,
    name character varying(128) NOT NULL,
    tools_json jsonb,
    status character varying(16) NOT NULL,
    snapshot_kind character varying(16) DEFAULT 'legacy_full'::character varying NOT NULL,
    resume_eligible boolean DEFAULT true NOT NULL,
    base_message_count integer DEFAULT 0 NOT NULL,
    message_count integer DEFAULT 0 NOT NULL,
    context_message_count integer DEFAULT 0 NOT NULL,
    context_bytes integer DEFAULT 0 NOT NULL,
    messages_json jsonb NOT NULL,
    create_time timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    update_time timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    started_at timestamp(3) with time zone DEFAULT CURRENT_TIMESTAMP(3) NOT NULL,
    finished_at timestamp(3) with time zone DEFAULT CURRENT_TIMESTAMP(3) NOT NULL
);
ALTER TABLE ONLY public.subagent_runs ALTER COLUMN id SET (pg_attver=27529136);
ALTER TABLE ONLY public.subagent_runs ALTER COLUMN session_id SET (pg_attver=27529136);
ALTER TABLE ONLY public.subagent_runs ALTER COLUMN agent_instance_id SET (pg_attver=27529136);
ALTER TABLE ONLY public.subagent_runs ALTER COLUMN run_id SET (pg_attver=27529136);
ALTER TABLE ONLY public.subagent_runs ALTER COLUMN previous_run_id SET (pg_attver=27529136);
ALTER TABLE ONLY public.subagent_runs ALTER COLUMN run_no SET (pg_attver=27529136);
ALTER TABLE ONLY public.subagent_runs ALTER COLUMN parent_instance_id SET (pg_attver=27529136);
ALTER TABLE ONLY public.subagent_runs ALTER COLUMN depth SET (pg_attver=27529136);
ALTER TABLE ONLY public.subagent_runs ALTER COLUMN name SET (pg_attver=27529136);
ALTER TABLE ONLY public.subagent_runs ALTER COLUMN tools_json SET (pg_attver=27529136);
ALTER TABLE ONLY public.subagent_runs ALTER COLUMN status SET (pg_attver=27529136);
ALTER TABLE ONLY public.subagent_runs ALTER COLUMN snapshot_kind SET (pg_attver=27529136);
ALTER TABLE ONLY public.subagent_runs ALTER COLUMN resume_eligible SET (pg_attver=27529136);
ALTER TABLE ONLY public.subagent_runs ALTER COLUMN base_message_count SET (pg_attver=27529136);
ALTER TABLE ONLY public.subagent_runs ALTER COLUMN message_count SET (pg_attver=27529136);
ALTER TABLE ONLY public.subagent_runs ALTER COLUMN context_message_count SET (pg_attver=27529136);
ALTER TABLE ONLY public.subagent_runs ALTER COLUMN context_bytes SET (pg_attver=27529136);
ALTER TABLE ONLY public.subagent_runs ALTER COLUMN messages_json SET (pg_attver=27529136);
ALTER TABLE ONLY public.subagent_runs ALTER COLUMN create_time SET (pg_attver=27529136);
ALTER TABLE ONLY public.subagent_runs ALTER COLUMN update_time SET (pg_attver=27529136);
ALTER TABLE ONLY public.subagent_runs ALTER COLUMN started_at SET (pg_attver=27529136);
ALTER TABLE ONLY public.subagent_runs ALTER COLUMN finished_at SET (pg_attver=27529136);


--
-- Name: subagent_runs_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.subagent_runs ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.subagent_runs_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: titles; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.titles (
    session_id character varying(36) NOT NULL,
    title character varying(128) NOT NULL,
    is_manual boolean DEFAULT false NOT NULL,
    trace_id character varying(36) NOT NULL,
    update_time timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    create_time timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL
);
ALTER TABLE ONLY public.titles ALTER COLUMN session_id SET (pg_attver=27564272);
ALTER TABLE ONLY public.titles ALTER COLUMN title SET (pg_attver=27564272);
ALTER TABLE ONLY public.titles ALTER COLUMN is_manual SET (pg_attver=27564272);
ALTER TABLE ONLY public.titles ALTER COLUMN trace_id SET (pg_attver=27564272);
ALTER TABLE ONLY public.titles ALTER COLUMN update_time SET (pg_attver=27564272);
ALTER TABLE ONLY public.titles ALTER COLUMN create_time SET (pg_attver=27564272);


--
-- Name: titles_deleted; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.titles_deleted (
    session_id character varying(36) NOT NULL,
    title character varying(128) NOT NULL,
    trace_id character varying(36) NOT NULL,
    update_time timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    create_time timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    deleted_at timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    deletion_id character varying(36) NOT NULL
);
ALTER TABLE ONLY public.titles_deleted ALTER COLUMN session_id SET (pg_attver=27575200);
ALTER TABLE ONLY public.titles_deleted ALTER COLUMN title SET (pg_attver=27575200);
ALTER TABLE ONLY public.titles_deleted ALTER COLUMN trace_id SET (pg_attver=27575200);
ALTER TABLE ONLY public.titles_deleted ALTER COLUMN update_time SET (pg_attver=27575200);
ALTER TABLE ONLY public.titles_deleted ALTER COLUMN create_time SET (pg_attver=27575200);
ALTER TABLE ONLY public.titles_deleted ALTER COLUMN deleted_at SET (pg_attver=27575200);
ALTER TABLE ONLY public.titles_deleted ALTER COLUMN deletion_id SET (pg_attver=27575200);


--
-- Name: tool_calls; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.tool_calls (
    id bigint NOT NULL,
    session_id character varying(36) NOT NULL,
    turn_id character varying(36) NOT NULL,
    tool_call_id character varying(64) NOT NULL,
    name character varying(128) NOT NULL,
    arguments text NOT NULL,
    result text,
    status character varying(16) DEFAULT 'pending'::character varying NOT NULL,
    create_time timestamp(3) with time zone DEFAULT CURRENT_TIMESTAMP(3) NOT NULL,
    update_time timestamp(3) with time zone DEFAULT CURRENT_TIMESTAMP(3) NOT NULL
);
ALTER TABLE ONLY public.tool_calls ALTER COLUMN id SET (pg_attver=27590576);
ALTER TABLE ONLY public.tool_calls ALTER COLUMN session_id SET (pg_attver=27590576);
ALTER TABLE ONLY public.tool_calls ALTER COLUMN turn_id SET (pg_attver=27590576);
ALTER TABLE ONLY public.tool_calls ALTER COLUMN tool_call_id SET (pg_attver=27590576);
ALTER TABLE ONLY public.tool_calls ALTER COLUMN name SET (pg_attver=27590576);
ALTER TABLE ONLY public.tool_calls ALTER COLUMN arguments SET (pg_attver=27590576);
ALTER TABLE ONLY public.tool_calls ALTER COLUMN result SET (pg_attver=27590576);
ALTER TABLE ONLY public.tool_calls ALTER COLUMN status SET (pg_attver=27590576);
ALTER TABLE ONLY public.tool_calls ALTER COLUMN create_time SET (pg_attver=27590576);
ALTER TABLE ONLY public.tool_calls ALTER COLUMN update_time SET (pg_attver=27590576);


--
-- Name: tool_calls_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.tool_calls ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.tool_calls_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: turn_usage; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.turn_usage (
    id bigint NOT NULL,
    session_id character varying(36) NOT NULL,
    trace_id character varying(36) NOT NULL,
    user_id character varying(36) NOT NULL,
    usage_json text NOT NULL,
    total_tokens integer NOT NULL,
    model character varying(64),
    context_tokens integer DEFAULT 0 NOT NULL,
    created_at timestamp(3) with time zone DEFAULT CURRENT_TIMESTAMP(3) NOT NULL
);
ALTER TABLE ONLY public.turn_usage ALTER COLUMN id SET (pg_attver=27613968);
ALTER TABLE ONLY public.turn_usage ALTER COLUMN session_id SET (pg_attver=27613968);
ALTER TABLE ONLY public.turn_usage ALTER COLUMN trace_id SET (pg_attver=27613968);
ALTER TABLE ONLY public.turn_usage ALTER COLUMN user_id SET (pg_attver=27613968);
ALTER TABLE ONLY public.turn_usage ALTER COLUMN usage_json SET (pg_attver=27613968);
ALTER TABLE ONLY public.turn_usage ALTER COLUMN total_tokens SET (pg_attver=27613968);
ALTER TABLE ONLY public.turn_usage ALTER COLUMN model SET (pg_attver=27613968);
ALTER TABLE ONLY public.turn_usage ALTER COLUMN context_tokens SET (pg_attver=27613968);
ALTER TABLE ONLY public.turn_usage ALTER COLUMN created_at SET (pg_attver=27613968);


--
-- Name: turn_usage_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

ALTER TABLE public.turn_usage ALTER COLUMN id ADD GENERATED BY DEFAULT AS IDENTITY (
    SEQUENCE NAME public.turn_usage_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1
);


--
-- Name: user_llm_credentials; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.user_llm_credentials (
    user_id character varying(64) NOT NULL,
    api_key character varying(512) NOT NULL,
    update_time timestamp(3) with time zone DEFAULT CURRENT_TIMESTAMP(3) NOT NULL,
    create_time timestamp(3) with time zone DEFAULT CURRENT_TIMESTAMP(3) NOT NULL
);
ALTER TABLE ONLY public.user_llm_credentials ALTER COLUMN user_id SET (pg_attver=27632288);
ALTER TABLE ONLY public.user_llm_credentials ALTER COLUMN api_key SET (pg_attver=27632288);
ALTER TABLE ONLY public.user_llm_credentials ALTER COLUMN update_time SET (pg_attver=27632288);
ALTER TABLE ONLY public.user_llm_credentials ALTER COLUMN create_time SET (pg_attver=27632288);


--
-- Name: users; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.users (
    user_id character varying(36) NOT NULL,
    username public.citext NOT NULL,
    password character varying(255) NOT NULL,
    status character varying(16) DEFAULT 'active'::character varying NOT NULL,
    update_time timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    create_time timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL
);
ALTER TABLE ONLY public.users ALTER COLUMN user_id SET (pg_attver=27648896);
ALTER TABLE ONLY public.users ALTER COLUMN username SET (pg_attver=27648896);
ALTER TABLE ONLY public.users ALTER COLUMN password SET (pg_attver=27648896);
ALTER TABLE ONLY public.users ALTER COLUMN status SET (pg_attver=27648896);
ALTER TABLE ONLY public.users ALTER COLUMN update_time SET (pg_attver=27648896);
ALTER TABLE ONLY public.users ALTER COLUMN create_time SET (pg_attver=27648896);


--
-- Name: users_deleted; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.users_deleted (
    user_id character varying(36) NOT NULL,
    username character varying(64) NOT NULL,
    password character varying(255) NOT NULL,
    status character varying(16) DEFAULT 'active'::character varying NOT NULL,
    update_time timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    create_time timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    deleted_at timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    deletion_id character varying(36) NOT NULL
);
ALTER TABLE ONLY public.users_deleted ALTER COLUMN user_id SET (pg_attver=27667680);
ALTER TABLE ONLY public.users_deleted ALTER COLUMN username SET (pg_attver=27667680);
ALTER TABLE ONLY public.users_deleted ALTER COLUMN password SET (pg_attver=27667680);
ALTER TABLE ONLY public.users_deleted ALTER COLUMN status SET (pg_attver=27667680);
ALTER TABLE ONLY public.users_deleted ALTER COLUMN update_time SET (pg_attver=27667680);
ALTER TABLE ONLY public.users_deleted ALTER COLUMN create_time SET (pg_attver=27667680);
ALTER TABLE ONLY public.users_deleted ALTER COLUMN deleted_at SET (pg_attver=27667680);
ALTER TABLE ONLY public.users_deleted ALTER COLUMN deletion_id SET (pg_attver=27667680);


--
-- Name: attachments_deleted attachments_deleted_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.attachments_deleted
    ADD CONSTRAINT attachments_deleted_pkey PRIMARY KEY (id, deletion_id);


--
-- Name: attachments attachments_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.attachments
    ADD CONSTRAINT attachments_pkey PRIMARY KEY (id);


--
-- Name: context_compactions context_compactions_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.context_compactions
    ADD CONSTRAINT context_compactions_pkey PRIMARY KEY (id);


--
-- Name: file_versions file_versions_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.file_versions
    ADD CONSTRAINT file_versions_pkey PRIMARY KEY (id);


--
-- Name: llm_raw_log llm_raw_log_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.llm_raw_log
    ADD CONSTRAINT llm_raw_log_pkey PRIMARY KEY (id);


--
-- Name: message_search_projection message_search_projection_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.message_search_projection
    ADD CONSTRAINT message_search_projection_pkey PRIMARY KEY (message_id);


--
-- Name: messages_deleted messages_deleted_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.messages_deleted
    ADD CONSTRAINT messages_deleted_pkey PRIMARY KEY (id);


--
-- Name: messages messages_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.messages
    ADD CONSTRAINT messages_pkey PRIMARY KEY (id);


--
-- Name: model_catalog_entries model_catalog_entries_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.model_catalog_entries
    ADD CONSTRAINT model_catalog_entries_pkey PRIMARY KEY (name);


--
-- Name: model_catalog_entry_efforts model_catalog_entry_efforts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.model_catalog_entry_efforts
    ADD CONSTRAINT model_catalog_entry_efforts_pkey PRIMARY KEY (model_name, effort);


--
-- Name: model_catalog_settings model_catalog_settings_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.model_catalog_settings
    ADD CONSTRAINT model_catalog_settings_pkey PRIMARY KEY (id);


--
-- Name: scheduled_attachments_deleted scheduled_attachments_deleted_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scheduled_attachments_deleted
    ADD CONSTRAINT scheduled_attachments_deleted_pkey PRIMARY KEY (id);


--
-- Name: scheduled_attachments scheduled_attachments_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scheduled_attachments
    ADD CONSTRAINT scheduled_attachments_pkey PRIMARY KEY (id);


--
-- Name: scheduled_context_compactions scheduled_context_compactions_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scheduled_context_compactions
    ADD CONSTRAINT scheduled_context_compactions_pkey PRIMARY KEY (id);


--
-- Name: scheduled_execution_receipts scheduled_execution_receipts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scheduled_execution_receipts
    ADD CONSTRAINT scheduled_execution_receipts_pkey PRIMARY KEY (occurrence_id);


--
-- Name: scheduled_message_search_projection scheduled_message_search_projection_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scheduled_message_search_projection
    ADD CONSTRAINT scheduled_message_search_projection_pkey PRIMARY KEY (message_id);


--
-- Name: scheduled_messages_deleted scheduled_messages_deleted_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scheduled_messages_deleted
    ADD CONSTRAINT scheduled_messages_deleted_pkey PRIMARY KEY (id);


--
-- Name: scheduled_messages scheduled_messages_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scheduled_messages
    ADD CONSTRAINT scheduled_messages_pkey PRIMARY KEY (id);


--
-- Name: scheduled_resource_drafts scheduled_resource_drafts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scheduled_resource_drafts
    ADD CONSTRAINT scheduled_resource_drafts_pkey PRIMARY KEY (task_id);


--
-- Name: scheduled_resource_versions scheduled_resource_versions_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scheduled_resource_versions
    ADD CONSTRAINT scheduled_resource_versions_pkey PRIMARY KEY (task_id, resource_revision);


--
-- Name: scheduled_sessions_deleted scheduled_sessions_deleted_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scheduled_sessions_deleted
    ADD CONSTRAINT scheduled_sessions_deleted_pkey PRIMARY KEY (session_id);


--
-- Name: scheduled_sessions scheduled_sessions_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scheduled_sessions
    ADD CONSTRAINT scheduled_sessions_pkey PRIMARY KEY (session_id);


--
-- Name: scheduled_subagent_instances scheduled_subagent_instances_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scheduled_subagent_instances
    ADD CONSTRAINT scheduled_subagent_instances_pkey PRIMARY KEY (id);


--
-- Name: scheduled_subagent_runs scheduled_subagent_runs_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scheduled_subagent_runs
    ADD CONSTRAINT scheduled_subagent_runs_pkey PRIMARY KEY (id);


--
-- Name: scheduled_task_runs scheduled_task_runs_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scheduled_task_runs
    ADD CONSTRAINT scheduled_task_runs_pkey PRIMARY KEY (id);


--
-- Name: scheduled_task_search_projection scheduled_task_search_projection_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scheduled_task_search_projection
    ADD CONSTRAINT scheduled_task_search_projection_pkey PRIMARY KEY (task_id);


--
-- Name: scheduled_tasks scheduled_tasks_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scheduled_tasks
    ADD CONSTRAINT scheduled_tasks_pkey PRIMARY KEY (task_id);


--
-- Name: scheduled_title_search_projection scheduled_title_search_projection_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scheduled_title_search_projection
    ADD CONSTRAINT scheduled_title_search_projection_pkey PRIMARY KEY (session_id);


--
-- Name: scheduled_titles_deleted scheduled_titles_deleted_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scheduled_titles_deleted
    ADD CONSTRAINT scheduled_titles_deleted_pkey PRIMARY KEY (session_id);


--
-- Name: scheduled_titles scheduled_titles_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scheduled_titles
    ADD CONSTRAINT scheduled_titles_pkey PRIMARY KEY (session_id);


--
-- Name: scheduled_tool_calls scheduled_tool_calls_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scheduled_tool_calls
    ADD CONSTRAINT scheduled_tool_calls_pkey PRIMARY KEY (id);


--
-- Name: scheduled_turn_usage scheduled_turn_usage_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scheduled_turn_usage
    ADD CONSTRAINT scheduled_turn_usage_pkey PRIMARY KEY (id);


--
-- Name: sessions_deleted sessions_deleted_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sessions_deleted
    ADD CONSTRAINT sessions_deleted_pkey PRIMARY KEY (session_id);


--
-- Name: sessions sessions_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sessions
    ADD CONSTRAINT sessions_pkey PRIMARY KEY (session_id);


--
-- Name: subagent_instances subagent_instances_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.subagent_instances
    ADD CONSTRAINT subagent_instances_pkey PRIMARY KEY (id);


--
-- Name: subagent_runs subagent_runs_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.subagent_runs
    ADD CONSTRAINT subagent_runs_pkey PRIMARY KEY (id);


--
-- Name: titles_deleted titles_deleted_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.titles_deleted
    ADD CONSTRAINT titles_deleted_pkey PRIMARY KEY (session_id);


--
-- Name: titles titles_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.titles
    ADD CONSTRAINT titles_pkey PRIMARY KEY (session_id);


--
-- Name: tool_calls tool_calls_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.tool_calls
    ADD CONSTRAINT tool_calls_pkey PRIMARY KEY (id);


--
-- Name: turn_usage turn_usage_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.turn_usage
    ADD CONSTRAINT turn_usage_pkey PRIMARY KEY (id);


--
-- Name: messages uk_messages_client_msg_id; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.messages
    ADD CONSTRAINT uk_messages_client_msg_id UNIQUE (client_msg_id);


--
-- Name: scheduled_messages uk_scheduled_messages_client_msg_id; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scheduled_messages
    ADD CONSTRAINT uk_scheduled_messages_client_msg_id UNIQUE (client_msg_id);


--
-- Name: scheduled_execution_receipts uk_scheduled_receipt_run; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scheduled_execution_receipts
    ADD CONSTRAINT uk_scheduled_receipt_run UNIQUE (run_id);


--
-- Name: scheduled_execution_receipts uk_scheduled_receipt_session; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scheduled_execution_receipts
    ADD CONSTRAINT uk_scheduled_receipt_session UNIQUE (session_id);


--
-- Name: scheduled_resource_versions uk_scheduled_resource_request; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scheduled_resource_versions
    ADD CONSTRAINT uk_scheduled_resource_request UNIQUE (task_id, request_id);


--
-- Name: scheduled_sessions uk_scheduled_sessions_occurrence; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scheduled_sessions
    ADD CONSTRAINT uk_scheduled_sessions_occurrence UNIQUE (occurrence_id);


--
-- Name: scheduled_sessions uk_scheduled_sessions_run; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scheduled_sessions
    ADD CONSTRAINT uk_scheduled_sessions_run UNIQUE (run_id);


--
-- Name: scheduled_subagent_instances uk_scheduled_subagent_instances_session_instance; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scheduled_subagent_instances
    ADD CONSTRAINT uk_scheduled_subagent_instances_session_instance UNIQUE (session_id, agent_instance_id);


--
-- Name: scheduled_subagent_runs uk_scheduled_subagent_runs_instance_run_no; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scheduled_subagent_runs
    ADD CONSTRAINT uk_scheduled_subagent_runs_instance_run_no UNIQUE (session_id, agent_instance_id, run_no);


--
-- Name: scheduled_subagent_runs uk_scheduled_subagent_runs_session_run; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scheduled_subagent_runs
    ADD CONSTRAINT uk_scheduled_subagent_runs_session_run UNIQUE (session_id, run_id);


--
-- Name: scheduled_task_runs uk_scheduled_task_occurrence; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scheduled_task_runs
    ADD CONSTRAINT uk_scheduled_task_occurrence UNIQUE (occurrence_id);


--
-- Name: scheduled_task_runs uk_scheduled_task_run_id; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scheduled_task_runs
    ADD CONSTRAINT uk_scheduled_task_run_id UNIQUE (run_id);


--
-- Name: scheduled_task_runs uk_scheduled_task_slot; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scheduled_task_runs
    ADD CONSTRAINT uk_scheduled_task_slot UNIQUE (task_id, scheduled_for);


--
-- Name: scheduled_tool_calls uk_scheduled_tool_calls_session_call; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scheduled_tool_calls
    ADD CONSTRAINT uk_scheduled_tool_calls_session_call UNIQUE (session_id, tool_call_id);


--
-- Name: sessions uk_sessions_converted_from_scheduled; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sessions
    ADD CONSTRAINT uk_sessions_converted_from_scheduled UNIQUE (converted_from_scheduled_session_id);


--
-- Name: subagent_instances uk_subagent_instances_session_instance; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.subagent_instances
    ADD CONSTRAINT uk_subagent_instances_session_instance UNIQUE (session_id, agent_instance_id);


--
-- Name: subagent_runs uk_subagent_runs_instance_run_no; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.subagent_runs
    ADD CONSTRAINT uk_subagent_runs_instance_run_no UNIQUE (session_id, agent_instance_id, run_no);


--
-- Name: subagent_runs uk_subagent_runs_session_run; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.subagent_runs
    ADD CONSTRAINT uk_subagent_runs_session_run UNIQUE (session_id, run_id);


--
-- Name: tool_calls uk_tool_calls_session_call; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.tool_calls
    ADD CONSTRAINT uk_tool_calls_session_call UNIQUE (session_id, tool_call_id);


--
-- Name: users uk_users_username; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.users
    ADD CONSTRAINT uk_users_username UNIQUE (username);


--
-- Name: file_versions uk_version_id; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.file_versions
    ADD CONSTRAINT uk_version_id UNIQUE (version_id);


--
-- Name: user_llm_credentials user_llm_credentials_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.user_llm_credentials
    ADD CONSTRAINT user_llm_credentials_pkey PRIMARY KEY (user_id);


--
-- Name: users_deleted users_deleted_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.users_deleted
    ADD CONSTRAINT users_deleted_pkey PRIMARY KEY (user_id);


--
-- Name: users users_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.users
    ADD CONSTRAINT users_pkey PRIMARY KEY (user_id);


--
-- Name: idx_attachments_deleted_deletion; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_attachments_deleted_deletion ON public.attachments_deleted USING btree (deletion_id);


--
-- Name: idx_attachments_deleted_session; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_attachments_deleted_session ON public.attachments_deleted USING btree (session_id);


--
-- Name: idx_ctx_comp_session; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_ctx_comp_session ON public.context_compactions USING btree (session_id, id);


--
-- Name: idx_llm_raw_session_seq; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_llm_raw_session_seq ON public.llm_raw_log USING btree (session_id, seq, frame_index);


--
-- Name: idx_llm_raw_time; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_llm_raw_time ON public.llm_raw_log USING btree (msg_time);


--
-- Name: idx_llm_raw_trace_seq; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_llm_raw_trace_seq ON public.llm_raw_log USING btree (trace_id, seq);


--
-- Name: idx_messages_deleted_deletion; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_messages_deleted_deletion ON public.messages_deleted USING btree (deletion_id);


--
-- Name: idx_messages_deleted_session; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_messages_deleted_session ON public.messages_deleted USING btree (session_id);


--
-- Name: idx_messages_session_index; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_messages_session_index ON public.messages USING btree (session_id, msg_index);


--
-- Name: idx_messages_session_time; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_messages_session_time ON public.messages USING btree (session_id, msg_time);


--
-- Name: idx_model_catalog_entries_order; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_model_catalog_entries_order ON public.model_catalog_entries USING btree (sort_order, name);


--
-- Name: idx_projection_bm25; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_projection_bm25 ON public.message_search_projection USING paradedb (((user_id)::pdb.literal_normalized), ((session_id)::pdb.literal_normalized), message_id, ((content)::pdb.jieba));


--
-- Name: idx_projection_session_time; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_projection_session_time ON public.message_search_projection USING btree (session_id, msg_time DESC, message_id DESC);


--
-- Name: idx_projection_user; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_projection_user ON public.message_search_projection USING btree (user_id);


--
-- Name: idx_sched_message_search_bm25; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_sched_message_search_bm25 ON public.scheduled_message_search_projection USING paradedb (((user_id)::pdb.literal_normalized), ((task_id)::pdb.literal_normalized), ((session_id)::pdb.literal_normalized), message_id, ((content)::pdb.jieba));


--
-- Name: idx_sched_task_search_bm25; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_sched_task_search_bm25 ON public.scheduled_task_search_projection USING paradedb (((user_id)::pdb.literal_normalized), task_id, ((name)::pdb.jieba), ((prompt)::pdb.jieba));


--
-- Name: idx_sched_title_search_bm25; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_sched_title_search_bm25 ON public.scheduled_title_search_projection USING paradedb (((user_id)::pdb.literal_normalized), ((task_id)::pdb.literal_normalized), ((title)::pdb.jieba));


--
-- Name: idx_scheduled_attachments_deleted_deletion; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_scheduled_attachments_deleted_deletion ON public.scheduled_attachments_deleted USING btree (deletion_id);


--
-- Name: idx_scheduled_attachments_deleted_session; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_scheduled_attachments_deleted_session ON public.scheduled_attachments_deleted USING btree (session_id);


--
-- Name: idx_scheduled_ctx_comp_session; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_scheduled_ctx_comp_session ON public.scheduled_context_compactions USING btree (session_id, id);


--
-- Name: idx_scheduled_messages_deleted_deletion; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_scheduled_messages_deleted_deletion ON public.scheduled_messages_deleted USING btree (deletion_id);


--
-- Name: idx_scheduled_messages_deleted_session; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_scheduled_messages_deleted_session ON public.scheduled_messages_deleted USING btree (session_id);


--
-- Name: idx_scheduled_messages_session_index; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_scheduled_messages_session_index ON public.scheduled_messages USING btree (session_id, msg_index);


--
-- Name: idx_scheduled_messages_session_time; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_scheduled_messages_session_time ON public.scheduled_messages USING btree (session_id, msg_time);


--
-- Name: idx_scheduled_receipt_status; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_scheduled_receipt_status ON public.scheduled_execution_receipts USING btree (status, lease_until, accepted_at);


--
-- Name: idx_scheduled_receipt_task; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_scheduled_receipt_task ON public.scheduled_execution_receipts USING btree (task_id, status);


--
-- Name: idx_scheduled_resource_drafts_owner; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_scheduled_resource_drafts_owner ON public.scheduled_resource_drafts USING btree (user_id);


--
-- Name: idx_scheduled_resource_versions_owner; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_scheduled_resource_versions_owner ON public.scheduled_resource_versions USING btree (user_id);


--
-- Name: idx_scheduled_sessions_deleted_deletion; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_scheduled_sessions_deleted_deletion ON public.scheduled_sessions_deleted USING btree (deletion_id);


--
-- Name: idx_scheduled_sessions_deleted_task; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_scheduled_sessions_deleted_task ON public.scheduled_sessions_deleted USING btree (task_id);


--
-- Name: idx_scheduled_sessions_deleted_user; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_scheduled_sessions_deleted_user ON public.scheduled_sessions_deleted USING btree (user_id);


--
-- Name: idx_scheduled_sessions_task_created; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_scheduled_sessions_task_created ON public.scheduled_sessions USING btree (task_id, user_id, create_time DESC, session_id DESC);


--
-- Name: idx_scheduled_sessions_task_updated; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_scheduled_sessions_task_updated ON public.scheduled_sessions USING btree (task_id, user_id, update_time DESC, session_id DESC);


--
-- Name: idx_scheduled_sessions_user_create; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_scheduled_sessions_user_create ON public.scheduled_sessions USING btree (user_id, create_time DESC, session_id DESC);


--
-- Name: idx_scheduled_sessions_user_update; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_scheduled_sessions_user_update ON public.scheduled_sessions USING btree (user_id, update_time DESC, session_id DESC);


--
-- Name: idx_scheduled_subagent_instances_session_parent; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_scheduled_subagent_instances_session_parent ON public.scheduled_subagent_instances USING btree (session_id, parent_instance_id);


--
-- Name: idx_scheduled_subagent_runs_session_instance_run_no; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_scheduled_subagent_runs_session_instance_run_no ON public.scheduled_subagent_runs USING btree (session_id, agent_instance_id, run_no);


--
-- Name: idx_scheduled_task_due_lease; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_scheduled_task_due_lease ON public.scheduled_task_runs USING btree (status, next_attempt_at, lease_until);


--
-- Name: idx_scheduled_task_history; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_scheduled_task_history ON public.scheduled_task_runs USING btree (task_id, user_id, scheduled_for DESC, id DESC);


--
-- Name: idx_scheduled_task_session_source; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_scheduled_task_session_source ON public.scheduled_task_runs USING btree (session_id, session_source);


--
-- Name: idx_scheduled_task_session_status; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_scheduled_task_session_status ON public.scheduled_task_runs USING btree (session_id, status);


--
-- Name: idx_scheduled_tasks_due; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_scheduled_tasks_due ON public.scheduled_tasks USING btree (deleted_at, enabled, next_run_at);


--
-- Name: idx_scheduled_tasks_owner_history; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_scheduled_tasks_owner_history ON public.scheduled_tasks USING btree (user_id, deleted_at, create_time DESC, task_id DESC);


--
-- Name: idx_scheduled_tasks_owner_update_history; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_scheduled_tasks_owner_update_history ON public.scheduled_tasks USING btree (user_id, deleted_at, update_time DESC, task_id DESC);


--
-- Name: idx_scheduled_titles_deleted_deletion; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_scheduled_titles_deleted_deletion ON public.scheduled_titles_deleted USING btree (deletion_id);


--
-- Name: idx_scheduled_turn_usage_session_time; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_scheduled_turn_usage_session_time ON public.scheduled_turn_usage USING btree (session_id, created_at);


--
-- Name: idx_scheduled_turn_usage_trace; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_scheduled_turn_usage_trace ON public.scheduled_turn_usage USING btree (trace_id);


--
-- Name: idx_sessions_deleted_deletion; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_sessions_deleted_deletion ON public.sessions_deleted USING btree (deletion_id);


--
-- Name: idx_sessions_deleted_user; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_sessions_deleted_user ON public.sessions_deleted USING btree (user_id);


--
-- Name: idx_sessions_user_create; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_sessions_user_create ON public.sessions USING btree (user_id, create_time DESC, session_id DESC);


--
-- Name: idx_sessions_user_update; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_sessions_user_update ON public.sessions USING btree (user_id, update_time DESC, session_id DESC);


--
-- Name: idx_subagent_instances_session_parent; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_subagent_instances_session_parent ON public.subagent_instances USING btree (session_id, parent_instance_id);


--
-- Name: idx_subagent_runs_session_instance_run_no; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_subagent_runs_session_instance_run_no ON public.subagent_runs USING btree (session_id, agent_instance_id, run_no);


--
-- Name: idx_titles_deleted_deletion; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_titles_deleted_deletion ON public.titles_deleted USING btree (deletion_id);


--
-- Name: idx_turn_usage_session_time; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_turn_usage_session_time ON public.turn_usage USING btree (session_id, created_at);


--
-- Name: idx_turn_usage_trace; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_turn_usage_trace ON public.turn_usage USING btree (trace_id);


--
-- Name: idx_user_path_time; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_user_path_time ON public.file_versions USING btree (user_id, "left"((path)::text, 255), create_time);


--
-- Name: idx_users_deleted_deletion; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_users_deleted_deletion ON public.users_deleted USING btree (deletion_id);


--
-- Name: ix_attachments_session; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX ix_attachments_session ON public.attachments USING btree (session_id);


--
-- Name: ix_attachments_session_created; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX ix_attachments_session_created ON public.attachments USING btree (session_id, create_time);


--
-- Name: ix_attachments_user_session; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX ix_attachments_user_session ON public.attachments USING btree (user_id, session_id);


--
-- Name: ix_scheduled_attachments_session; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX ix_scheduled_attachments_session ON public.scheduled_attachments USING btree (session_id);


--
-- Name: ix_scheduled_attachments_user_session; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX ix_scheduled_attachments_user_session ON public.scheduled_attachments USING btree (user_id, session_id);


--
-- Name: ix_scheduled_tool_calls_session_turn; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX ix_scheduled_tool_calls_session_turn ON public.scheduled_tool_calls USING btree (session_id, turn_id);


--
-- Name: ix_tool_calls_session_turn; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX ix_tool_calls_session_turn ON public.tool_calls USING btree (session_id, turn_id);


--
-- Name: uk_user_path_version; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uk_user_path_version ON public.file_versions USING btree (user_id, "left"((path)::text, 255), version_id);


--
-- Name: llm_raw_log trg_llm_raw_log_update_time; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER trg_llm_raw_log_update_time BEFORE UPDATE ON public.llm_raw_log FOR EACH ROW EXECUTE FUNCTION public.blowball_touch_update_time('millisecond');


--
-- Name: messages trg_messages_search_projection_delete; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER trg_messages_search_projection_delete AFTER DELETE ON public.messages FOR EACH ROW EXECUTE FUNCTION public.sync_message_search_projection();


--
-- Name: messages trg_messages_search_projection_write; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER trg_messages_search_projection_write AFTER INSERT OR UPDATE OF session_id, msg_time, agent, role, event_type, content, run_id, agent_instance_id ON public.messages FOR EACH ROW EXECUTE FUNCTION public.sync_message_search_projection();


--
-- Name: messages trg_messages_update_time; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER trg_messages_update_time BEFORE UPDATE ON public.messages FOR EACH ROW EXECUTE FUNCTION public.blowball_touch_update_time('second');


--
-- Name: scheduled_execution_receipts trg_scheduled_execution_receipts_update_time; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER trg_scheduled_execution_receipts_update_time BEFORE UPDATE ON public.scheduled_execution_receipts FOR EACH ROW EXECUTE FUNCTION public.blowball_touch_update_time('millisecond');


--
-- Name: scheduled_messages trg_scheduled_messages_search_projection_delete; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER trg_scheduled_messages_search_projection_delete AFTER DELETE ON public.scheduled_messages FOR EACH ROW EXECUTE FUNCTION public.sync_scheduled_message_search_projection();


--
-- Name: scheduled_messages trg_scheduled_messages_search_projection_write; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER trg_scheduled_messages_search_projection_write AFTER INSERT OR UPDATE OF session_id, msg_time, agent, role, event_type, content, run_id, agent_instance_id ON public.scheduled_messages FOR EACH ROW EXECUTE FUNCTION public.sync_scheduled_message_search_projection();


--
-- Name: scheduled_messages trg_scheduled_messages_update_time; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER trg_scheduled_messages_update_time BEFORE UPDATE ON public.scheduled_messages FOR EACH ROW EXECUTE FUNCTION public.blowball_touch_update_time('second');


--
-- Name: scheduled_resource_drafts trg_scheduled_resource_drafts_update_time; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER trg_scheduled_resource_drafts_update_time BEFORE UPDATE ON public.scheduled_resource_drafts FOR EACH ROW EXECUTE FUNCTION public.blowball_touch_update_time('millisecond');


--
-- Name: scheduled_sessions trg_scheduled_sessions_search_projection_delete; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER trg_scheduled_sessions_search_projection_delete AFTER DELETE ON public.scheduled_sessions FOR EACH ROW EXECUTE FUNCTION public.sync_scheduled_session_search_projection();


--
-- Name: scheduled_sessions trg_scheduled_sessions_update_time; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER trg_scheduled_sessions_update_time BEFORE UPDATE ON public.scheduled_sessions FOR EACH ROW EXECUTE FUNCTION public.blowball_touch_update_time('second');


--
-- Name: scheduled_subagent_instances trg_scheduled_subagent_instances_update_time; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER trg_scheduled_subagent_instances_update_time BEFORE UPDATE ON public.scheduled_subagent_instances FOR EACH ROW EXECUTE FUNCTION public.blowball_touch_update_time('millisecond');


--
-- Name: scheduled_subagent_runs trg_scheduled_subagent_runs_update_time; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER trg_scheduled_subagent_runs_update_time BEFORE UPDATE ON public.scheduled_subagent_runs FOR EACH ROW EXECUTE FUNCTION public.blowball_touch_update_time('millisecond');


--
-- Name: scheduled_task_runs trg_scheduled_task_runs_update_time; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER trg_scheduled_task_runs_update_time BEFORE UPDATE ON public.scheduled_task_runs FOR EACH ROW EXECUTE FUNCTION public.blowball_touch_update_time('second');


--
-- Name: scheduled_tasks trg_scheduled_tasks_search_projection_delete; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER trg_scheduled_tasks_search_projection_delete AFTER DELETE ON public.scheduled_tasks FOR EACH ROW EXECUTE FUNCTION public.sync_scheduled_task_search_projection();


--
-- Name: scheduled_tasks trg_scheduled_tasks_search_projection_write; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER trg_scheduled_tasks_search_projection_write AFTER INSERT OR UPDATE OF user_id, name, prompt, deleted_at, update_time ON public.scheduled_tasks FOR EACH ROW EXECUTE FUNCTION public.sync_scheduled_task_search_projection();


--
-- Name: scheduled_tasks trg_scheduled_tasks_update_time; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER trg_scheduled_tasks_update_time BEFORE UPDATE ON public.scheduled_tasks FOR EACH ROW EXECUTE FUNCTION public.blowball_touch_update_time('second');


--
-- Name: scheduled_titles trg_scheduled_titles_search_projection_delete; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER trg_scheduled_titles_search_projection_delete AFTER DELETE ON public.scheduled_titles FOR EACH ROW EXECUTE FUNCTION public.sync_scheduled_title_search_projection();


--
-- Name: scheduled_titles trg_scheduled_titles_search_projection_write; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER trg_scheduled_titles_search_projection_write AFTER INSERT OR UPDATE OF session_id, title ON public.scheduled_titles FOR EACH ROW EXECUTE FUNCTION public.sync_scheduled_title_search_projection();


--
-- Name: scheduled_titles trg_scheduled_titles_update_time; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER trg_scheduled_titles_update_time BEFORE UPDATE ON public.scheduled_titles FOR EACH ROW EXECUTE FUNCTION public.blowball_touch_update_time('second');


--
-- Name: scheduled_tool_calls trg_scheduled_tool_calls_update_time; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER trg_scheduled_tool_calls_update_time BEFORE UPDATE ON public.scheduled_tool_calls FOR EACH ROW EXECUTE FUNCTION public.blowball_touch_update_time('millisecond');


--
-- Name: sessions trg_sessions_update_time; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER trg_sessions_update_time BEFORE UPDATE ON public.sessions FOR EACH ROW EXECUTE FUNCTION public.blowball_touch_update_time('second');


--
-- Name: subagent_instances trg_subagent_instances_update_time; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER trg_subagent_instances_update_time BEFORE UPDATE ON public.subagent_instances FOR EACH ROW EXECUTE FUNCTION public.blowball_touch_update_time('millisecond');


--
-- Name: subagent_runs trg_subagent_runs_update_time; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER trg_subagent_runs_update_time BEFORE UPDATE ON public.subagent_runs FOR EACH ROW EXECUTE FUNCTION public.blowball_touch_update_time('second');


--
-- Name: titles trg_titles_update_time; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER trg_titles_update_time BEFORE UPDATE ON public.titles FOR EACH ROW EXECUTE FUNCTION public.blowball_touch_update_time('second');


--
-- Name: tool_calls trg_tool_calls_update_time; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER trg_tool_calls_update_time BEFORE UPDATE ON public.tool_calls FOR EACH ROW EXECUTE FUNCTION public.blowball_touch_update_time('millisecond');


--
-- Name: user_llm_credentials trg_user_llm_credentials_update_time; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER trg_user_llm_credentials_update_time BEFORE UPDATE ON public.user_llm_credentials FOR EACH ROW EXECUTE FUNCTION public.blowball_touch_update_time('millisecond');


--
-- Name: users trg_users_update_time; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER trg_users_update_time BEFORE UPDATE ON public.users FOR EACH ROW EXECUTE FUNCTION public.blowball_touch_update_time('second');


--
-- Name: attachments fk_attachments_session; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.attachments
    ADD CONSTRAINT fk_attachments_session FOREIGN KEY (session_id) REFERENCES public.sessions(session_id) ON DELETE CASCADE;


--
-- Name: context_compactions fk_ctx_comp_session; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.context_compactions
    ADD CONSTRAINT fk_ctx_comp_session FOREIGN KEY (session_id) REFERENCES public.sessions(session_id) ON DELETE CASCADE;


--
-- Name: messages fk_messages_session; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.messages
    ADD CONSTRAINT fk_messages_session FOREIGN KEY (session_id) REFERENCES public.sessions(session_id) ON DELETE CASCADE;


--
-- Name: model_catalog_entry_efforts fk_model_catalog_entry_efforts_model; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.model_catalog_entry_efforts
    ADD CONSTRAINT fk_model_catalog_entry_efforts_model FOREIGN KEY (model_name) REFERENCES public.model_catalog_entries(name) ON DELETE CASCADE;


--
-- Name: scheduled_attachments fk_scheduled_attachments_session; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scheduled_attachments
    ADD CONSTRAINT fk_scheduled_attachments_session FOREIGN KEY (session_id) REFERENCES public.scheduled_sessions(session_id) ON DELETE CASCADE;


--
-- Name: scheduled_context_compactions fk_scheduled_ctx_comp_session; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scheduled_context_compactions
    ADD CONSTRAINT fk_scheduled_ctx_comp_session FOREIGN KEY (session_id) REFERENCES public.scheduled_sessions(session_id) ON DELETE CASCADE;


--
-- Name: scheduled_messages fk_scheduled_messages_session; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scheduled_messages
    ADD CONSTRAINT fk_scheduled_messages_session FOREIGN KEY (session_id) REFERENCES public.scheduled_sessions(session_id) ON DELETE CASCADE;


--
-- Name: scheduled_subagent_instances fk_scheduled_subagent_instances_session; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scheduled_subagent_instances
    ADD CONSTRAINT fk_scheduled_subagent_instances_session FOREIGN KEY (session_id) REFERENCES public.scheduled_sessions(session_id) ON DELETE CASCADE;


--
-- Name: scheduled_subagent_runs fk_scheduled_subagent_runs_session; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scheduled_subagent_runs
    ADD CONSTRAINT fk_scheduled_subagent_runs_session FOREIGN KEY (session_id) REFERENCES public.scheduled_sessions(session_id) ON DELETE CASCADE;


--
-- Name: scheduled_titles fk_scheduled_titles_session; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scheduled_titles
    ADD CONSTRAINT fk_scheduled_titles_session FOREIGN KEY (session_id) REFERENCES public.scheduled_sessions(session_id) ON DELETE CASCADE;


--
-- Name: scheduled_tool_calls fk_scheduled_tool_calls_session; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scheduled_tool_calls
    ADD CONSTRAINT fk_scheduled_tool_calls_session FOREIGN KEY (session_id) REFERENCES public.scheduled_sessions(session_id) ON DELETE CASCADE;


--
-- Name: scheduled_turn_usage fk_scheduled_turn_usage_session; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scheduled_turn_usage
    ADD CONSTRAINT fk_scheduled_turn_usage_session FOREIGN KEY (session_id) REFERENCES public.scheduled_sessions(session_id) ON DELETE CASCADE;


--
-- Name: sessions fk_sessions_user; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sessions
    ADD CONSTRAINT fk_sessions_user FOREIGN KEY (user_id) REFERENCES public.users(user_id) ON DELETE CASCADE;


--
-- Name: subagent_instances fk_subagent_instances_session; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.subagent_instances
    ADD CONSTRAINT fk_subagent_instances_session FOREIGN KEY (session_id) REFERENCES public.sessions(session_id) ON DELETE CASCADE;


--
-- Name: subagent_runs fk_subagent_runs_session; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.subagent_runs
    ADD CONSTRAINT fk_subagent_runs_session FOREIGN KEY (session_id) REFERENCES public.sessions(session_id) ON DELETE CASCADE;


--
-- Name: titles fk_titles_session; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.titles
    ADD CONSTRAINT fk_titles_session FOREIGN KEY (session_id) REFERENCES public.sessions(session_id) ON DELETE CASCADE;


--
-- Name: tool_calls fk_tool_calls_session; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.tool_calls
    ADD CONSTRAINT fk_tool_calls_session FOREIGN KEY (session_id) REFERENCES public.sessions(session_id) ON DELETE CASCADE;


--
-- Name: turn_usage fk_turn_usage_session; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.turn_usage
    ADD CONSTRAINT fk_turn_usage_session FOREIGN KEY (session_id) REFERENCES public.sessions(session_id) ON DELETE CASCADE;


--
-- PostgreSQL database dump complete
--

